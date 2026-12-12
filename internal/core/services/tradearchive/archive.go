// Package tradearchive keeps markets' past trades, for backtests and anyone reading them
// over the API. Polymarket keeps a market's trades for three years, but lists them only
// newest first, a page of 1000 at a time, with no start or end for a market: going back a
// year in a busy market reads hundreds of pages. So the archive keeps what it reads, and
// records which spans of each market it holds whole, so that a later ask reads only what is
// missing: the trades since, and those further back.
//
// A market missing trades is filled in the background, one fill a market at a time and
// as many at once as the admin lets; asks for the same market share its fill. An ask waits
// as long as it says, then answers with what is held, and how far the fill has got.
package tradearchive

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

var _ ports.TradeArchive = (*Archive)(nil)

const (
	// Settle is how long Polymarket may take to list a trade: a window ends this long ago
	// at the latest, and a fill holds no later trades whole.
	Settle = time.Minute

	// DefaultLimit and MaxLimit are how many trades a page gives.
	DefaultLimit = 1000
	MaxLimit     = 10_000

	// caller is whose the fills' requests are, for the Polymarket client's fair share: one
	// turn among the users', however many fills run.
	caller = domain.UserID("trade-archive")

	// fillTries is how many times a fill starts over, on a cursor gone stale, before it
	// gives up.
	fillTries = 3

	// emptyPages is how many empty pages with a cursor on a fill takes before it stops.
	emptyPages = 3
)

var (
	// ErrFull is the archive at its storage cap with nothing left to evict.
	ErrFull = errors.New("the archive is full: an admin can raise its storage cap")

	errNoProgress = errors.New("the fill made no progress: ask again later")
)

// Settings are the admin's, as they are now.
type Settings struct {
	On     bool
	Months int   // how far back the archive goes
	Cap    int64 // bytes its trades may take
	Fills  int   // fills running at once
}

type Deps struct {
	Feed     ports.MarketTradeFeed
	Repo     ports.TradeArchiveRepository
	Settings func() Settings
	Logger   logging.Logger
	Now      func() time.Time
}

// Archive serves markets' archived trades, filling what it lacks.
type Archive struct {
	d   Deps
	log logging.Logger

	// ctx is what fills run under, done once the archive closes.
	ctx    context.Context
	cancel context.CancelFunc
	fills  sync.WaitGroup

	mu      sync.Mutex
	jobs    map[domain.MarketID]*job
	failed  map[domain.MarketID]string // why a market's last fill stopped short
	running int                        // fills holding a turn
	freed   chan struct{}              // closed as a turn is given back, or the settings change
}

// job is a market's fill: what it is to hold, and its end.
type job struct {
	lo, hi time.Time // the span wanted whole; under Archive.mu
	gen    int       // how often an ask widened it; under Archive.mu
	queued bool      // waiting for its turn; under Archive.mu
	done   chan struct{}
}

func New(d Deps) *Archive {
	if d.Now == nil {
		d.Now = time.Now
	}

	ctx, cancel := context.WithCancel(context.Background())

	return &Archive{
		d:      d,
		log:    d.Logger.With("component", "tradearchive"),
		ctx:    ctx,
		cancel: cancel,
		jobs:   make(map[domain.MarketID]*job),
		failed: make(map[domain.MarketID]string),
		freed:  make(chan struct{}),
	}
}

// Close stops the fills, which keep what they held so far, and waits for them to end.
func (a *Archive) Close(ctx context.Context) error {
	a.cancel()

	ended := make(chan struct{})
	go func() {
		a.fills.Wait()
		close(ended)
	}()

	select {
	case <-ended:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Wake has fills waiting for a turn look again, as when the admin let more run at once.
func (a *Archive) Wake() {
	a.mu.Lock()
	defer a.mu.Unlock()

	close(a.freed)
	a.freed = make(chan struct{})
}

// horizon is how far back the archive goes at now: no fill reads past it, and no trade
// before it is served.
func horizon(s Settings, now time.Time) time.Time {
	return now.AddDate(0, -max(s.Months, 1), 0).Truncate(time.Second)
}

// ArchivedTrades serves a market's trades from Since to Until, as far as they are held,
// filling what is missing in the background. It waits up to q.Wait for the fill.
func (a *Archive) ArchivedTrades(ctx context.Context, q ports.ArchiveQuery) (ports.ArchivePage, error) {
	s := a.d.Settings()
	if !s.On {
		return ports.ArchivePage{}, domain.ErrTradeArchiveOff
	}

	limit, err := checkQuery(q)
	if err != nil {
		return ports.ArchivePage{}, err
	}

	now := a.d.Now()
	since, until := window(s, now, q.Since, q.Until)
	page := ports.ArchivePage{Since: since, Until: until}

	if until.Before(since) {
		// Nothing the archive goes back to, or nothing listed yet.
		page.Complete = true
		return page, nil
	}

	if err := a.d.Repo.Touch(ctx, q.Market, now); err != nil {
		return ports.ArchivePage{}, err
	}

	spans, err := a.d.Repo.Spans(ctx, q.Market)
	if err != nil {
		return ports.ArchivePage{}, err
	}

	if !covered(spans, since, until) {
		j := a.want(q.Market, since, until)

		if q.Wait > 0 {
			t := time.NewTimer(q.Wait)

			select {
			case <-j.done:
			case <-t.C:
			case <-ctx.Done():
				t.Stop()
				return ports.ArchivePage{}, ctx.Err()
			}

			t.Stop()
		}

		if spans, err = a.d.Repo.Spans(ctx, q.Market); err != nil {
			return ports.ArchivePage{}, err
		}
	}

	page.Complete = covered(spans, since, until)
	page.HeldFrom = heldFrom(spans, until)

	a.mu.Lock()
	_, page.Filling = a.jobs[q.Market]
	if !page.Complete {
		page.Failed = a.failed[q.Market]
	}
	a.mu.Unlock()

	page.Trades, page.Next, err = a.d.Repo.Trades(ctx, q.Market, since, until, q.Cursor, limit)
	if err != nil {
		return ports.ArchivePage{}, err
	}

	return page, nil
}

func checkQuery(q ports.ArchiveQuery) (int, error) {
	switch {
	case len(q.Market) < 3 || q.Market[:2] != "0x":
		return 0, fmt.Errorf("%w: name the market by its condition ID, 0x…", domain.ErrInvalidInput)
	case q.Since.IsZero():
		return 0, fmt.Errorf("%w: since: say from when", domain.ErrInvalidInput)
	case !q.Until.IsZero() && q.Until.Before(q.Since):
		return 0, fmt.Errorf("%w: until is before since", domain.ErrInvalidInput)
	case q.Limit < 0 || q.Limit > MaxLimit:
		return 0, fmt.Errorf("%w: limit: from 1 to %d", domain.ErrInvalidInput, MaxLimit)
	case q.Wait < 0:
		return 0, fmt.Errorf("%w: wait: none or more", domain.ErrInvalidInput)
	case q.Limit == 0:
		return DefaultLimit, nil
	default:
		return q.Limit, nil
	}
}

// window is the window served for since and until, to the second: from no further back
// than the horizon, to no later than Settle ago.
func window(s Settings, now, since, until time.Time) (time.Time, time.Time) {
	since = ceilSecond(since)
	if h := horizon(s, now); since.Before(h) {
		since = h
	}

	latest := now.Add(-Settle).Truncate(time.Second)
	if until.IsZero() || until.After(latest) {
		until = latest
	}

	return since.UTC(), until.Truncate(time.Second).UTC()
}

func ceilSecond(t time.Time) time.Time {
	if r := t.Truncate(time.Second); !r.Equal(t) {
		return r.Add(time.Second)
	}

	return t
}

// covered says the spans hold every trade from lo to hi whole.
func covered(spans []ports.ArchiveSpan, lo, hi time.Time) bool {
	for _, s := range spans {
		if !s.Until.Before(hi) && (!s.Since.After(lo) || s.First) {
			return true
		}
	}

	return false
}

// heldFrom is where the span holding until starts: the trades up to until are held from
// there; zero for none.
func heldFrom(spans []ports.ArchiveSpan, until time.Time) time.Time {
	for _, s := range spans {
		if !s.Since.After(until) && !s.Until.Before(until) {
			return s.Since
		}
	}

	return time.Time{}
}

// want is the market's fill, started for lo to hi, or the one running, widened to them.
func (a *Archive) want(market domain.MarketID, lo, hi time.Time) *job {
	a.mu.Lock()
	defer a.mu.Unlock()

	if j := a.jobs[market]; j != nil {
		if lo.Before(j.lo) {
			j.lo, j.gen = lo, j.gen+1
		}

		if hi.After(j.hi) {
			j.hi, j.gen = hi, j.gen+1
		}

		return j
	}

	j := &job{lo: lo, hi: hi, queued: true, done: make(chan struct{})}
	a.jobs[market] = j
	delete(a.failed, market)

	a.fills.Go(func() { a.run(market, j) })

	return j
}

// run fills the market until it holds what the job wants, then ends the job, unless an ask
// widened it meanwhile.
func (a *Archive) run(market domain.MarketID, j *job) {
	err := a.take(a.ctx)
	if err == nil {
		defer a.give()

		a.mu.Lock()
		j.queued = false
		a.mu.Unlock()

		err = a.fill(ports.WithUser(a.ctx, caller), market, j)
	}

	if err != nil && a.ctx.Err() == nil {
		a.log.Warn(a.ctx, "Trade archive fill stopped short", "market", market, logging.Err(err))
	}

	a.mu.Lock()
	delete(a.jobs, market)

	if err != nil && a.ctx.Err() == nil {
		a.failed[market] = err.Error()
	}
	a.mu.Unlock()

	close(j.done)
}

// fill walks the market's trades until it holds what the job wants whole. Two walks that
// end without it, the job not widened, and it gives up; a cursor gone stale has the walk
// start over from the newest trade, fillTries times at most.
func (a *Archive) fill(ctx context.Context, market domain.MarketID, j *job) error {
	var (
		gen          = -1
		walks, stale int
	)

	for {
		a.mu.Lock()
		lo, hi, now := j.lo, j.hi, j.gen
		a.mu.Unlock()

		if now != gen {
			gen, walks = now, 0
		}

		done, err := a.fillTo(ctx, market, lo, hi, walks < 2)

		switch {
		case errors.Is(err, ports.ErrStaleCursor) && stale < fillTries:
			stale++

			a.log.Info(ctx, "Trade archive cursor no longer taken: the fill starts from the newest trade", "market", market)
		case err != nil:
			return err
		case done:
			a.mu.Lock()
			widened := j.gen != gen
			a.mu.Unlock()

			if !widened {
				return nil
			}
		default:
			walks++
		}
	}
}

// fillTo says whether the market holds lo to hi whole, and if not, walks its trades
// towards them once, if it may.
func (a *Archive) fillTo(ctx context.Context, market domain.MarketID, lo, hi time.Time, mayWalk bool) (bool, error) {
	now := a.d.Now()
	s := a.d.Settings()

	// The horizon moved on since the ask: what is before it is no longer wanted.
	if h := horizon(s, now); lo.Before(h) {
		lo = h
	}

	spans, err := a.d.Repo.Spans(ctx, market)
	if err != nil {
		return false, err
	}

	if covered(spans, lo, hi) {
		return true, nil
	}

	if !mayWalk {
		return false, errNoProgress
	}

	return false, a.newFill(market, spans, hi, now, s).walk(ctx, lo)
}

// take waits for a fill's turn: fewer fills than the admin lets running.
func (a *Archive) take(ctx context.Context) error {
	for {
		a.mu.Lock()
		if a.running < max(a.d.Settings().Fills, 1) {
			a.running++
			a.mu.Unlock()

			return nil
		}

		freed := a.freed
		a.mu.Unlock()

		select {
		case <-freed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// give gives a fill's turn back.
func (a *Archive) give() {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.running--
	close(a.freed)
	a.freed = make(chan struct{})
}

// filling are the markets with a fill running or waiting: never evicted.
func (a *Archive) filling() []domain.MarketID {
	a.mu.Lock()
	defer a.mu.Unlock()

	out := make([]domain.MarketID, 0, len(a.jobs))
	for m := range a.jobs {
		out = append(out, m)
	}

	slices.Sort(out)

	return out
}

// fit evicts the markets read longest ago, whole, until the archive is within its cap,
// but those being filled. ErrFull says it could not.
func (a *Archive) fit(ctx context.Context) error {
	u, err := a.d.Repo.Usage(ctx)
	if err != nil {
		return err
	}

	limit := a.d.Settings().Cap
	if u.Bytes <= limit {
		return nil
	}

	perTrade := int64(0)
	if u.Trades > 0 {
		perTrade = u.Bytes / u.Trades
	}

	except := a.filling()

	for u.Bytes > limit {
		market, trades, ok, err := a.d.Repo.EvictLeastRead(ctx, except)
		if err != nil {
			return err
		}

		if !ok {
			return ErrFull
		}

		a.log.Info(ctx, "Trade archive evicted a market, at its storage cap", "market", market, "trades", trades)

		u.Trades -= trades
		u.Bytes = u.Trades * perTrade
	}

	return nil
}

// Sweep drops the trades from before the horizon, and evicts markets past the cap, as when
// the admin lowered it.
func (a *Archive) Sweep(ctx context.Context) {
	dropped, err := a.d.Repo.Sweep(ctx, horizon(a.d.Settings(), a.d.Now()))
	if err != nil {
		if ctx.Err() == nil {
			a.log.Warn(ctx, "Trade archive not swept", logging.Err(err))
		}

		return
	}

	if dropped > 0 {
		a.log.Info(ctx, "Trade archive swept", "trades", dropped)
	}

	if err := a.fit(ctx); err != nil && ctx.Err() == nil {
		a.log.Warn(ctx, "Trade archive over its storage cap", logging.Err(err))
	}
}

// RunSweeper sweeps every interval until ctx is done.
func (a *Archive) RunSweeper(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()

	for {
		a.Sweep(ctx)

		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Status is what the archive holds and does, for admins.
func (a *Archive) Status(ctx context.Context) (ports.ArchiveStatus, error) {
	u, err := a.d.Repo.Usage(ctx)
	if err != nil {
		return ports.ArchiveStatus{}, err
	}

	st := ports.ArchiveStatus{ArchiveUsage: u, Cap: a.d.Settings().Cap}

	a.mu.Lock()
	defer a.mu.Unlock()

	for _, j := range a.jobs {
		if j.queued {
			st.Queued++
		} else {
			st.Running++
		}
	}

	return st, nil
}
