package ports

import (
	"context"
	"time"
)

// Clock is the time a run goes by: the wall clock for a real run, or a backtest's
// simulated one. It rides the run's context, as its sandbox does, so every node's now,
// code's Date, a schedule and a Wait read the same clock.
type Clock interface {
	Now() time.Time
}

// SimulatedClock is a clock a Wait moves on instead of waiting: a backtest's. Until moves
// it on to t, doing what falls due on the way, and errs only when the run should stop.
type SimulatedClock interface {
	Clock
	Until(ctx context.Context, t time.Time) error
}

type clockKey struct{}

// WithClock has the work under ctx go by c.
func WithClock(ctx context.Context, c Clock) context.Context {
	return context.WithValue(ctx, clockKey{}, c)
}

// ClockOf is the clock the work under ctx goes by, or nil for the wall clock.
func ClockOf(ctx context.Context) Clock {
	c, _ := ctx.Value(clockKey{}).(Clock)

	return c
}

// Now is the time under ctx: its clock's, or else fallback's, or else the wall clock's.
func Now(ctx context.Context, fallback func() time.Time) time.Time {
	if c := ClockOf(ctx); c != nil {
		return c.Now()
	}

	if fallback != nil {
		return fallback()
	}

	return time.Now()
}

// Simulated is the simulated clock under ctx, if there is one.
func Simulated(ctx context.Context) (SimulatedClock, bool) {
	c, ok := ClockOf(ctx).(SimulatedClock)

	return c, ok
}
