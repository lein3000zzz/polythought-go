package backtests

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

var _ ports.SimulatedClock = (*clock)(nil)

// clock is a backtest's simulated clock: every node's now, code's Date, its schedules and
// its Waits go by it. Nothing really waits: a Wait moves it on, the market's past moving on
// with it, and it never goes back.
type clock struct {
	mu  sync.Mutex
	now time.Time
	end time.Time

	// pass does what falls due as the clock moves from one time to a later one: orders
	// filling as trades come, markets resolving. It may stop short, saying where. Nil for
	// nothing.
	pass func(ctx context.Context, from, to time.Time) (time.Time, error)
}

func newClock(start, end time.Time) *clock {
	return &clock{now: start, end: end}
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

// Until moves the clock on to t, as a run's Wait does, doing all that falls due on the way.
// A time past the end of the backtest's period stops the run waiting for it there.
func (c *clock) Until(ctx context.Context, t time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	end := t
	if t.After(c.end) {
		end = c.end
	}

	for c.Now().Before(end) {
		if err := c.move(ctx, end); err != nil {
			return err
		}
	}

	if t.After(c.end) {
		return fmt.Errorf("%w: the backtest's period ends at %s, before its wait would", engine.ErrStopped,
			c.end.UTC().Format(time.RFC3339))
	}

	return nil
}

// move moves the clock on toward t, never back, doing what falls due on the way: as far
// as t, or where what fell due stopped it.
func (c *clock) move(ctx context.Context, t time.Time) error {
	from := c.Now()
	if !t.After(from) {
		return nil
	}

	reached := t

	if c.pass != nil {
		r, err := c.pass(ctx, from, t)
		if err != nil {
			return err
		}

		reached = r
	}

	c.set(reached)

	return nil
}

// set puts the clock at t, if t is later.
func (c *clock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if t.After(c.now) {
		c.now = t
	}
}

// flags are where a backtest was not wholly true to the past: each kind of thing at each
// node once, counted.
type flags struct {
	mu   sync.Mutex
	list []domain.BacktestFlag
}

// add flags something at a node, or of the whole backtest for none.
func (f *flags) add(kind string, node domain.NodeID, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	i := slices.IndexFunc(f.list, func(g domain.BacktestFlag) bool {
		return g.Kind == kind && g.NodeID == node && g.Text == text
	})
	if i >= 0 {
		f.list[i].Count++
		return
	}

	f.list = append(f.list, domain.BacktestFlag{Kind: kind, NodeID: node, Text: text, Count: 1})
}

func (f *flags) all() []domain.BacktestFlag {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.list)
}
