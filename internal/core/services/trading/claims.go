package trading

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// Claims (see domain.Claim): an order keeps those of the item it was placed for. As the
// order fills, even in part and even hours later as it rests, its claims count for good
// in their nodes' memory; as it ends with nothing filled, they are released, unless the
// run that made them or another order of the item still holds them. Each step goes to
// the memory first and is then kept on the order, so a step cut short is taken again:
// every one may be taken twice.

var (
	_ ports.RunEnds = (*Service)(nil)
	_ ports.Ledger  = (*claimLedger)(nil)
)

// claimLedger settles the claims of each order recorded or updated, once it is: the
// trading service's every way of recording an order goes through it.
type claimLedger struct {
	ports.Ledger

	memory ports.ClaimMemory
	now    func() time.Time
	log    logging.Logger
}

func (l *claimLedger) Record(ctx context.Context, o domain.PlacedOrder, change *ports.LedgerChange) error {
	if err := l.Ledger.Record(ctx, o, change); err != nil {
		return err
	}

	l.settleLogged(ctx, o)

	return nil
}

func (l *claimLedger) Update(ctx context.Context, o domain.PlacedOrder, change *ports.LedgerChange) error {
	if err := l.Ledger.Update(ctx, o, change); err != nil {
		return err
	}

	l.settleLogged(ctx, o)

	return nil
}

// settleLogged settles o's claims; a failure is logged, as the order itself is recorded,
// and its claims are settled later.
func (l *claimLedger) settleLogged(ctx context.Context, o domain.PlacedOrder) {
	if err := l.settle(ctx, o); err != nil && l.log != nil {
		l.log.Warn(ctx, "Order's claims not settled: they are tried again later", "workflow_id", o.WorkflowID,
			"order_id", o.ID, logging.Err(err))
	}
}

// settle commits o's pending claims once it filled, and releases them once it ended with
// nothing filled; while it may still fill, they stay pending.
func (l *claimLedger) settle(ctx context.Context, o domain.PlacedOrder) error {
	pending := domain.ClaimIDs(o.Claims, domain.ClaimPending)
	if len(pending) == 0 {
		return nil
	}

	next := claimOutcome(o)

	switch next {
	case domain.ClaimPending:
		return nil
	case domain.ClaimCounted:
		if err := l.memory.Commit(ctx, pending, firstFill(o, l.now())); err != nil {
			return err
		}
	default:
		held, err := l.heldElsewhere(ctx, o)
		if err != nil {
			return err
		}

		free := slices.DeleteFunc(slices.Clone(pending), func(id domain.ClaimID) bool { return held[id] })
		if err := l.memory.Release(ctx, free); err != nil {
			return err
		}
	}

	claims := slices.Clone(o.Claims)
	for i := range claims {
		if claims[i].State == domain.ClaimPending {
			claims[i].State = next
		}
	}

	return l.Ledger.SetClaims(ctx, o.ID, claims)
}

// heldElsewhere are the claims the workflow's other orders still hold: those that may still
// fill, or filled but are not settled yet.
func (l *claimLedger) heldElsewhere(ctx context.Context, o domain.PlacedOrder) (map[domain.ClaimID]bool, error) {
	others, err := l.Ledger.Claiming(ctx, o.WorkflowID)
	if err != nil {
		return nil, err
	}

	held := map[domain.ClaimID]bool{}

	for _, other := range others {
		if other.ID == o.ID || claimOutcome(other) == domain.ClaimReleased {
			continue
		}

		for _, id := range domain.ClaimIDs(other.Claims, domain.ClaimPending) {
			held[id] = true
		}
	}

	return held, nil
}

// claimOutcome is what o's claims come to as it stands: counted once anything of it
// filled, a trade that failed on chain aside; pending while it may still fill; released
// once it ended with nothing filled.
func claimOutcome(o domain.PlacedOrder) domain.ClaimState {
	if shares, _, _ := o.Totals(); shares.IsPositive() {
		return domain.ClaimCounted
	}

	if o.Status == domain.OrderOpen || o.Status == domain.OrderPending {
		return domain.ClaimPending
	}

	return domain.ClaimReleased
}

// firstFill is when o first filled, as far as is known; now when it is not.
func firstFill(o domain.PlacedOrder, now time.Time) time.Time {
	var first time.Time

	for _, f := range o.Fills {
		if f.Status != domain.FillFailed && !f.At.IsZero() && (first.IsZero() || f.At.Before(first)) {
			first = f.At
		}
	}

	if first.IsZero() {
		return now.UTC()
	}

	return first
}

// claimed is the claims an order takes from its request, each pending; none without a
// memory to count them in.
func (s *Service) claimed(claims []domain.Claim) []domain.Claim {
	if s.d.Claims == nil || len(claims) == 0 {
		return nil
	}

	out := slices.Clone(claims)
	for i := range out {
		out[i].State = domain.ClaimPending
	}

	return out
}

// RunEnded lets go of what a run that ended held of its claims: those no order of their
// items holds any more are released, as no order of them filled.
func (s *Service) RunEnded(ctx context.Context, w domain.WorkflowID, run domain.ExecutionID) {
	if s.d.Claims == nil {
		return
	}

	unlock := s.lock(w)
	defer unlock()

	if err := s.runEnded(ctx, w, run); err != nil {
		s.d.Logger.Warn(ctx, "Run's claims not let go: released once the server starts again", "workflow_id", w,
			"execution_id", run, logging.Err(err))
	}
}

func (s *Service) runEnded(ctx context.Context, w domain.WorkflowID, run domain.ExecutionID) error {
	ids, err := s.d.Claims.EndRun(ctx, run)
	if err != nil || len(ids) == 0 {
		return err
	}

	held, err := s.claimsHeld(ctx, w)
	if err != nil {
		return err
	}

	return s.d.Claims.Release(ctx, slices.DeleteFunc(ids, func(id domain.ClaimID) bool { return held[id] }))
}

// claimsHeld are the claims of a workflow's orders, or of every workflow's for an empty
// one, that may still fill or filled but are not settled yet.
func (s *Service) claimsHeld(ctx context.Context, w domain.WorkflowID) (map[domain.ClaimID]bool, error) {
	orders, err := s.d.Ledger.Claiming(ctx, w)
	if err != nil {
		return nil, err
	}

	held := map[domain.ClaimID]bool{}

	for _, o := range orders {
		if claimOutcome(o) == domain.ClaimReleased {
			continue
		}

		for _, id := range domain.ClaimIDs(o.Claims, domain.ClaimPending) {
			held[id] = true
		}
	}

	return held, nil
}

// SettleClaims settles the claims of orders that came to something but whose claims are
// still pending: settling them was cut short.
func (s *Service) SettleClaims(ctx context.Context) error {
	l, ok := s.d.Ledger.(*claimLedger)
	if !ok {
		return nil
	}

	orders, err := l.Claiming(ctx, "")
	if err != nil {
		return err
	}

	var errs []error

	for _, o := range orders {
		if claimOutcome(o) == domain.ClaimPending {
			continue
		}

		if err := s.settleOne(ctx, l, o.ID, o.WorkflowID); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

func (s *Service) settleOne(ctx context.Context, l *claimLedger, id domain.OrderID, w domain.WorkflowID) error {
	unlock := s.lock(w)
	defer unlock()

	o, err := l.Order(ctx, id) // as it is now
	if err != nil {
		return err
	}

	return l.settle(ctx, o)
}

// RecoverClaims settles what a stop left of claims, as the server starts, before any run
// does: the claims of orders that came to something, then the pending entries no run
// holds any more, those no order holds released. A waiting run keeps its own.
func (s *Service) RecoverClaims(ctx context.Context) error {
	if s.d.Claims == nil {
		return nil
	}

	if err := s.SettleClaims(ctx); err != nil {
		return err
	}

	ids, err := s.d.Claims.Orphans(ctx)
	if err != nil || len(ids) == 0 {
		return err
	}

	held, err := s.claimsHeld(ctx, "")
	if err != nil {
		return err
	}

	free := slices.DeleteFunc(ids, func(id domain.ClaimID) bool { return held[id] })
	if len(free) > 0 {
		s.d.Logger.Info(ctx, "Claims no run or order held released", "claims", len(free))
	}

	return s.d.Claims.Release(ctx, free)
}

// SettleClaimsEvery settles claims cut short now and then until ctx is done.
func (s *Service) SettleClaimsEvery(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}

		if err := s.SettleClaims(ctx); err != nil && ctx.Err() == nil {
			s.d.Logger.Warn(ctx, "Orders' claims not settled", logging.Err(err))
		}
	}
}
