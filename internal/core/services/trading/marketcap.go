package trading

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// A user's cap on one market across all their workflows. Every buy is checked against it
// here, where every order goes, whichever node, code, plugin or agent sends it. A market
// is its condition, both outcomes. What counts is what the user's workflows hold there,
// at cost, and what their buys resting on the book or pending may still spend, at their
// limits; then the buy itself, at its limit. Paper and live are capped apart. A sell is
// never checked: it takes money out of the market.
//
// One user's buys in one market and mode pass the check one at a time, through the
// market's gate. On paper, a buy holds the gate until it is in the books. Live, a buy let
// through counts in the gate's pending dollars until it is recorded, which happens under
// the gate, before it is sent. So two workflows buying at once cannot both slip under.

var _ ports.Exposures = (*Service)(nil)

// gateKey names one user's market in one mode.
type gateKey struct {
	owner  domain.UserID
	mode   domain.TradingMode
	market domain.MarketID
}

// marketGate lets one user's buys in one market and mode past their cap one at a time.
type marketGate struct {
	mu      sync.Mutex
	pending decimal.Decimal // what live buys let through may spend, not in the books yet
	users   int             // under Service.mu: those that hold the gate or wait for it
}

// enterGate is the gate of k, made if need be. leaveGate gives it back: it goes once no
// one has it.
func (s *Service) enterGate(k gateKey) *marketGate {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.gates == nil {
		s.gates = map[gateKey]*marketGate{}
	}

	g, ok := s.gates[k]
	if !ok {
		g = &marketGate{}
		s.gates[k] = g
	}

	g.users++

	return g
}

func (s *Service) leaveGate(k gateKey, g *marketGate) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if g.users--; g.users == 0 {
		delete(s.gates, k)
	}
}

// marketHold is what a buy let past its cap holds until it is in the books, or never will
// be: on paper its market's gate; live, its dollars in the gate's pending. A nil hold
// holds nothing.
type marketHold struct {
	s      *Service
	key    gateKey
	g      *marketGate
	locked bool            // paper: it holds the gate
	value  decimal.Decimal // live: what it counts in pending
	once   sync.Once
}

// release ends the hold.
func (h *marketHold) release() {
	if h == nil {
		return
	}

	h.once.Do(func() {
		if h.locked {
			h.g.mu.Unlock()
		} else {
			h.g.mu.Lock()
			h.g.pending = h.g.pending.Sub(h.value)
			h.g.mu.Unlock()
		}

		h.s.leaveGate(h.key, h.g)
	})
}

// record writes a live buy in the books and ends its hold, under the gate: a buy checked
// meanwhile sees it in the books or in pending, never in both or neither.
func (h *marketHold) record(write func() error) error {
	if h == nil || h.locked {
		return write()
	}

	h.g.mu.Lock()
	err := write()

	ended := false
	h.once.Do(func() {
		h.g.pending = h.g.pending.Sub(h.value)
		ended = true
	})
	h.g.mu.Unlock()

	if ended {
		h.s.leaveGate(h.key, h.g)
	}

	return err
}

// admitMarket checks a buy against its owner's cap on its market, or says why not. Let
// through, it holds the market as marketHold says. A sell, and a buy with no cap, hold
// nothing.
func (s *Service) admitMarket(ctx context.Context, o domain.PlacedOrder) (*marketHold, string, error) {
	if o.Side != domain.SideBuy {
		return nil, "", nil
	}

	limit, ok, err := s.marketCap(ctx, o.OwnerID, o.Mode)
	if err != nil || !ok {
		return nil, "", err
	}

	key := gateKey{owner: o.OwnerID, mode: o.Mode, market: o.MarketID}
	g := s.enterGate(key)
	g.mu.Lock()

	h := &marketHold{s: s, key: key, g: g, locked: true}

	held, resting, err := s.inMarket(ctx, key)
	if err != nil {
		h.release()
		return nil, "", err
	}

	used, adds := held.Add(resting).Add(g.pending), spends(o)
	if used.Add(adds).GreaterThan(limit) {
		h.release()
		return nil, overMarketCap(o.Mode, limit, used, adds), nil
	}

	if o.Mode == domain.ModeLive {
		g.pending = g.pending.Add(adds)
		h.locked, h.value = false, adds
		g.mu.Unlock()
	}

	return h, "", nil
}

// overMarketCap says why a buy is refused: what it would add, the cap, what is in the
// market already, and what is left.
func overMarketCap(mode domain.TradingMode, limit, used, adds decimal.Decimal) string {
	return fmt.Sprintf("$%s would go over the $%s your workflows together may put in one market %s, your cap: "+
		"$%s in it already, held at cost or in resting buys, $%s left",
		adds.StringFixed(2), limit.StringFixed(2), modeWords(mode), used.StringFixed(2),
		decimal.Max(limit.Sub(used), decimal.Zero).StringFixed(2))
}

func modeWords(mode domain.TradingMode) string {
	if mode == domain.ModeLive {
		return "live"
	}

	return "on paper"
}

// marketCap is the user's cap on one market in mode, if they set one.
func (s *Service) marketCap(ctx context.Context, owner domain.UserID, mode domain.TradingMode) (decimal.Decimal, bool, error) {
	if s.d.Users == nil {
		return decimal.Zero, false, nil
	}

	u, err := s.d.Users.ByID(ctx, owner)
	if err != nil {
		return decimal.Zero, false, err
	}

	limit, ok := u.MarketCaps.Of(mode)

	return limit, ok, nil
}

// inMarket is what counts against k's cap in the books: what the user's workflows hold
// in the market, at cost, and what their buys resting or pending there may still spend.
func (s *Service) inMarket(ctx context.Context, k gateKey) (held, resting decimal.Decimal, err error) {
	e, err := s.d.Ledger.OwnerExposure(ctx, k.owner, k.mode, k.market)
	if err != nil {
		return decimal.Zero, decimal.Zero, err
	}

	for _, h := range e.Holdings {
		held = held.Add(h.Cost)
	}

	for _, o := range e.Buys {
		resting = resting.Add(unspent(o.PlacedOrder))
	}

	return held, resting, nil
}

// MarketRoom is the owner's cap on a market in mode, and what is left under it, for code
// to size its buys within it.
func (s *Service) MarketRoom(ctx context.Context, owner domain.UserID, mode domain.TradingMode, market domain.MarketID) (ports.MarketRoom, error) {
	limit, has, err := s.marketCap(ctx, owner, mode)
	if err != nil {
		return ports.MarketRoom{}, err
	}

	key := gateKey{owner: owner, mode: mode, market: market}
	g := s.enterGate(key)

	defer s.leaveGate(key, g)

	g.mu.Lock()
	defer g.mu.Unlock()

	held, resting, err := s.inMarket(ctx, key)
	if err != nil {
		return ports.MarketRoom{}, err
	}

	r := ports.MarketRoom{Mode: mode, Market: market, Cap: limit, HasCap: has, Held: held, Resting: resting.Add(g.pending)}
	r.Used = r.Held.Add(r.Resting)

	if has {
		r.Left = decimal.Max(limit.Sub(r.Used), decimal.Zero)
	}

	return r, nil
}

// HoldingsAcross are what all the owner's workflows hold in mode, by market and outcome,
// and their buys resting or on their way: in one market only when market is set.
func (s *Service) HoldingsAcross(ctx context.Context, owner domain.UserID, mode domain.TradingMode, market domain.MarketID) ([]ports.MarketHolding, error) {
	e, err := s.d.Ledger.OwnerExposure(ctx, owner, mode, market)
	if err != nil {
		return nil, err
	}

	type outcome struct {
		market domain.MarketID
		token  domain.TokenID
	}

	byOutcome := map[outcome]*ports.MarketHolding{}

	holder := func(market domain.MarketID, token domain.TokenID, w domain.WorkflowID, name string, deleted bool) *ports.MarketHolder {
		k := outcome{market, token}

		h, ok := byOutcome[k]
		if !ok {
			h = &ports.MarketHolding{Market: market, Token: token}
			byOutcome[k] = h
		}

		i := slices.IndexFunc(h.Workflows, func(b ports.MarketHolder) bool { return b.WorkflowID == w })
		if i < 0 {
			h.Workflows = append(h.Workflows, ports.MarketHolder{WorkflowID: w, Name: name, Deleted: deleted})
			i = len(h.Workflows) - 1
		}

		return &h.Workflows[i]
	}

	for _, h := range e.Holdings {
		by := holder(h.MarketID, h.TokenID, h.WorkflowID, h.Workflow, h.Deleted)
		by.Shares, by.Cost = by.Shares.Add(h.Shares), by.Cost.Add(h.Cost)
	}

	for _, o := range e.Buys {
		by := holder(o.MarketID, o.TokenID, o.WorkflowID, o.Workflow, o.Deleted)
		by.RestingShares = by.RestingShares.Add(sharesLeft(o.PlacedOrder))
		by.Resting = by.Resting.Add(unspent(o.PlacedOrder))
	}

	out := make([]ports.MarketHolding, 0, len(byOutcome))

	for _, h := range byOutcome {
		for _, by := range h.Workflows {
			h.Shares, h.Cost = h.Shares.Add(by.Shares), h.Cost.Add(by.Cost)
			h.RestingShares, h.Resting = h.RestingShares.Add(by.RestingShares), h.Resting.Add(by.Resting)
		}

		slices.SortFunc(h.Workflows, func(a, b ports.MarketHolder) int { return cmp.Compare(a.WorkflowID, b.WorkflowID) })
		out = append(out, *h)
	}

	slices.SortFunc(out, func(a, b ports.MarketHolding) int {
		return cmp.Or(cmp.Compare(a.Market, b.Market), cmp.Compare(a.Token, b.Token))
	})

	return out, nil
}

// sharesLeft is what a buy may still get: a buy of shares, those not filled yet; one of
// dollars, those its dollars left buy at its limit.
func sharesLeft(o domain.PlacedOrder) decimal.Decimal {
	if o.Dollars.IsPositive() {
		return unspent(o).Div(o.Price).RoundDown(shareDecimals)
	}

	return remaining(o)
}
