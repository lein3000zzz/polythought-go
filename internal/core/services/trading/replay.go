package trading

import (
	"context"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// Replay is a paper market replayed from the past, for a backtest: its resting orders wait
// in the queue at their price and fill as past trades come, as RestEvery fills them as the
// live market trades, and expire at their time. The backtest's clock is the service's Now.
type Replay struct{ w *paperWatch }

// Replay starts replaying the past to the paper orders resting on the book.
func (s *Service) Replay() *Replay {
	return &Replay{w: &paperWatch{s: s, other: map[domain.TokenID]domain.TokenID{}, seen: map[domain.OrderID][]sighting{}}}
}

// Open reads the resting orders again, expiring those whose time came, and says those still
// resting.
func (r *Replay) Open(ctx context.Context) ([]domain.PlacedOrder, error) {
	open, err := r.w.s.keepResting(ctx)
	if err != nil {
		return nil, err
	}

	r.w.keep(open)

	for _, o := range open {
		if _, ok := r.w.other[o.TokenID]; !ok {
			if t, ok := r.w.otherOf(ctx, o); ok {
				r.w.other[o.TokenID] = t
			}
		}
	}

	return open, nil
}

// Traded fills the resting orders a past trade reached, as a live one would, no more in all
// than its size, and says how much of it they took. Open must have been read first.
func (r *Replay) Traded(ctx context.Context, t domain.Trade) (decimal.Decimal, error) {
	return r.w.traded(ctx, t)
}

// Fill fills up to most of a resting order at its own price, as a maker, with no fee: where
// there are no past trades to fill it, and the past's prices say it would have. It says how
// much it filled.
func (r *Replay) Fill(ctx context.Context, id domain.OrderID, most decimal.Decimal) (decimal.Decimal, error) {
	o, took, err := r.w.s.paperMatch(ctx, id, func(o domain.PlacedOrder) (decimal.NullDecimal, decimal.Decimal) {
		return o.QueueAhead, most
	})
	if err == nil {
		r.w.set(o)
	}

	return took, err
}
