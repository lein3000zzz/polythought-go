package backtests

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// What the past does to a backtest's orders as its clock moves on: resting orders fill as
// past trades come, GTDs expire, and markets that resolve pay out at their close.

const (
	// archiveWarm is how long a backtest waits, the first time it needs a market's trades,
	// for the trade archive to read them from Polymarket; archiveWait how long after.
	archiveWarm = 2 * time.Minute
	archiveWait = 15 * time.Second
	// archivePage is how many trades one read of the archive takes.
	archivePage = 1000
)

// archived is how far the trade archive goes for a market, for a backtest.
type archived struct {
	warmed bool
	off    bool   // the archive is off, or cannot read the market: fills fall back
	why    string // why it did not hold the market's trades, the last time it did not
}

// tradesIn are a market's past trades from since to until, both included, the oldest
// first, and whether the trade archive held them all. Without them, fills fall back to
// recorded quotes or the historical price, flagged.
func (s *sim) tradesIn(ctx context.Context, market domain.MarketID, since, until time.Time) ([]domain.Trade, bool, error) {
	switch {
	case market == "":
		return nil, false, nil
	case s.d.deps.Archive == nil:
		s.flags.add(domain.FlagNoTrades, "", "There is no trade archive here: orders filled against recorded quotes, or "+
			"the historical price and the assumed spread.")

		return nil, false, nil
	}

	st := s.archived(market)

	if st.off {
		return nil, false, nil
	}

	wait := archiveWait

	if !st.warmed {
		// The first ask reads the rest of the period, so the archive fills it all at once.
		st.warmed, wait = true, archiveWarm

		if _, err := s.d.deps.Archive.ArchivedTrades(ctx, ports.ArchiveQuery{
			Market: market, Since: since, Until: s.b.To.Add(s.set.FillWindow), Limit: 1, Wait: wait,
		}); err != nil {
			return nil, false, s.archiveFailed(st, market, err)
		}
	}

	var out []domain.Trade

	q := ports.ArchiveQuery{Market: market, Since: since, Until: until, Limit: archivePage, Wait: wait}

	for {
		page, err := s.d.deps.Archive.ArchivedTrades(ctx, q)
		if err != nil {
			return nil, false, s.archiveFailed(st, market, err)
		}

		// Held only when every trade of the window is: the archive may go back less far,
		// or not have got there yet.
		if !page.Complete || page.Since.After(ceilSecond(since)) || page.Until.Before(until.Truncate(time.Second)) {
			if page.Failed != "" {
				st.off = true
			}

			st.why = fmt.Sprintf("the trade archive did not hold all of market %s's trades over the period", market)
			s.flags.add(domain.FlagNoTrades, "", fmt.Sprintf("The trade archive did not hold all of market %s's "+
				"trades over the period: orders there filled against recorded quotes, or the historical price and "+
				"the assumed spread.", market))

			return nil, false, nil
		}

		out = append(out, page.Trades...)

		if page.Next == "" {
			return out, true, nil
		}

		q.Cursor, q.Wait = page.Next, 0
	}
}

// archived is how far the trade archive goes for a market, for the backtest.
func (s *sim) archived(market domain.MarketID) *archived {
	s.mu.Lock()
	defer s.mu.Unlock()

	st := s.archive[market]
	if st == nil {
		st = &archived{}
		s.archive[market] = st
	}

	return st
}

// archiveWhy says why the trade archive did not hold a market's trades.
func (s *sim) archiveWhy(market domain.MarketID) string {
	if s.d.deps.Archive == nil {
		return "there is no trade archive here"
	}

	if why := s.archived(market).why; why != "" {
		return why
	}

	return "the trade archive did not hold them"
}

// ceilSecond is t to the second, rounded up, as the archive serves a window's start.
func ceilSecond(t time.Time) time.Time {
	if c := t.Truncate(time.Second); c.Before(t) {
		return c.Add(time.Second)
	}

	return t
}

// archiveFailed notes that the archive could not give a market's trades: off, or failing.
func (s *sim) archiveFailed(st *archived, market domain.MarketID, err error) error {
	st.off = true

	switch {
	case errors.Is(err, domain.ErrTradeArchiveOff):
		st.why = "the trade archive is off on this server"
		s.flags.add(domain.FlagNoTrades, "", "The trade archive is off on this server: orders filled against recorded "+
			"quotes, or the historical price and the assumed spread, not against past trades.")

		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	}

	st.why = fmt.Sprintf("the trade archive could not read market %s's trades: %v", market, err)
	s.flags.add(domain.FlagNoTrades, "", fmt.Sprintf("The trade archive could not read market %s's trades: %v", market, err))

	return nil
}

// tradeKey tells one past trade from another: the archive keeps a taker's trade once.
func tradeKey(t domain.Trade) string {
	return fmt.Sprintf("%s|%s|%s|%s|%s|%d", t.TxHash, t.TokenID, t.Side, t.Price, t.Size, t.At.Unix())
}

// left is what of a past trade no order of the backtest's took yet: two orders never share
// one trade's size.
func (s *sim) left(t domain.Trade) decimal.Decimal {
	s.mu.Lock()
	defer s.mu.Unlock()

	return decimal.Max(t.Size.Sub(s.used[tradeKey(t)]), decimal.Zero)
}

func (s *sim) take(t domain.Trade, shares decimal.Decimal) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.used[tradeKey(t)] = s.used[tradeKey(t)].Add(shares)
}

// otherToken is the other outcome of a token's market, "" for none.
func (s *sim) otherToken(ctx context.Context, market domain.MarketID, token domain.TokenID) domain.TokenID {
	m, err := s.market(ctx, market)
	if err != nil {
		return ""
	}

	tokens := m.TokenIDs()
	if len(tokens) != 2 {
		return ""
	}

	if tokens[0] == token {
		return tokens[1]
	}

	return tokens[0]
}

// asOn is a past trade as it was on a token: its price there and its taker's side. A trade
// on the market's other outcome is one on this at 1 less its price, its taker on the other
// side, as each outcome's book mirrors the other's.
func asOn(token, other domain.TokenID, t domain.Trade) (decimal.Decimal, domain.Side, bool) {
	switch {
	case t.TokenID == token:
		return t.Price, t.Side, true
	case other != "" && t.TokenID == other:
		side := domain.SideBuy
		if t.Side == domain.SideBuy {
			side = domain.SideSell
		}

		return one.Sub(t.Price), side, true
	}

	return decimal.Zero, "", false
}

// step is something that falls due as the clock moves on.
type step struct {
	at     time.Time
	trade  *domain.Trade      // a past trade reaching resting orders
	price  *domain.PricePoint // a past price, once known, for resting orders with no trades to fill them
	token  domain.TokenID     // the price's
	settle bool               // a market closing: what it pays out, and its orders cancelled
	expire bool               // a GTD's time
	mark   bool               // an edge of the equity curve's buckets: the account valued
}

// pass does what falls due as the clock moves from from to to, each at its time. It stops
// early, at the time, when it gave the workflow's Order activity something to run on, so
// that run starts then. It says the time it reached.
func (s *sim) pass(ctx context.Context, from, to time.Time) (time.Time, error) {
	open, err := s.replay.Open(ctx)
	if err != nil {
		return from, err
	}

	steps, err := s.steps(ctx, open, from, to)
	if err != nil {
		return from, err
	}

	for i, st := range steps {
		if err := ctx.Err(); err != nil {
			return from, err
		}

		s.clock.set(st.at)

		changed, err := s.apply(ctx, st)
		if err != nil {
			return st.at, err
		}

		// The equity curve has each fill and payout, and the account at each bucket's edge.
		if changed || st.mark {
			s.point(ctx, st.at)
		}

		// Everything of the same moment first: the next pass starts after it.
		if s.stopFor() && (i == len(steps)-1 || steps[i+1].at.After(st.at)) {
			return st.at, nil
		}
	}

	return to, nil
}

// steps are what falls due from from to to, in time order: the trades and prices that reach
// the resting orders, GTDs' times, the closes of the markets held or rested in, and, while
// anything is held or rests, the edges of the equity curve's buckets.
func (s *sim) steps(ctx context.Context, open []domain.PlacedOrder, from, to time.Time) ([]step, error) {
	var steps []step

	_, holdings := s.sb.Account(ctx)
	markets := map[domain.MarketID]bool{}

	if len(holdings) > 0 || len(open) > 0 {
		s.curveMu.Lock()
		edge, bucket := s.curve.next(from), s.curve.bucket
		s.curveMu.Unlock()

		for ; !edge.After(to); edge = edge.Add(bucket) {
			steps = append(steps, step{at: edge, mark: true})
		}
	}

	for _, h := range holdings {
		markets[h.MarketID] = true
	}

	tokens := map[domain.MarketID][]domain.TokenID{}

	for _, o := range open {
		markets[o.MarketID] = true

		if !slices.Contains(tokens[o.MarketID], o.TokenID) {
			tokens[o.MarketID] = append(tokens[o.MarketID], o.TokenID)
		}

		if o.Type == domain.OrderGTD && o.Expires.After(from) && !o.Expires.After(to) {
			steps = append(steps, step{at: o.Expires, expire: true})
		}
	}

	for id := range markets {
		if id == "" {
			continue
		}

		m, err := s.market(ctx, id)
		if err != nil {
			return nil, err
		}

		if m.ClosedAt.After(from) && !m.ClosedAt.After(to) {
			steps = append(steps, step{at: m.ClosedAt, settle: true})
		}
	}

	for id, toks := range tokens {
		trades, held, err := s.tradesIn(ctx, id, from, to)
		if err != nil {
			return nil, err
		}

		if held {
			for i := range trades {
				if trades[i].At.After(from) {
					steps = append(steps, step{at: trades[i].At, trade: &trades[i]})
				}
			}

			continue
		}

		for _, token := range toks {
			points, err := s.d.deps.Prices.Window(ctx, token, s.grain, from, to)
			if err != nil {
				return nil, err
			}

			// A price reaches the orders once its bucket ended, when it was known.
			for i := range points {
				if at := known(points[i], s.grain); at.After(from) {
					steps = append(steps, step{at: at, price: &points[i], token: token})
				}
			}
		}
	}

	// A market's close comes after what traded in it at the same moment.
	slices.SortStableFunc(steps, func(a, b step) int {
		return cmp.Or(a.at.Compare(b.at), cmp.Compare(boolInt(a.settle), boolInt(b.settle)))
	})

	return steps, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}

	return 0
}

// apply does what one step brings, and says whether it may have changed the account: an
// order filled, or a holding paid out.
func (s *sim) apply(ctx context.Context, st step) (bool, error) {
	switch {
	case st.settle:
		// Holdings in a market resolved by now pay out 1 or 0 a share; its resting orders are
		// cancelled.
		if err := s.sb.Trading().Settle(ctx); err != nil {
			return true, err
		}

		_, err := s.replay.Open(ctx)

		return true, err
	case st.expire:
		_, err := s.replay.Open(ctx) // expires the GTDs whose time came

		return false, err
	case st.trade != nil:
		t := *st.trade
		t.Size = s.left(t)

		if !t.Size.IsPositive() {
			return false, nil
		}

		took, err := s.replay.Traded(ctx, t)
		if took.IsPositive() {
			s.take(*st.trade, took)
		}

		return took.IsPositive(), err
	case st.price != nil:
		return s.fillAtPrice(ctx, st.token, st.price.Price)
	}

	return false, nil
}

// fillAtPrice fills the resting orders on a token with no past trades to fill them, when the
// historical price says a marketable order at their price would have filled: a buy once the
// price plus the assumed spread comes down to it, a sell once the price less it comes up.
// Flagged.
func (s *sim) fillAtPrice(ctx context.Context, token domain.TokenID, price decimal.Decimal) (bool, error) {
	open, err := s.replay.Open(ctx)
	if err != nil {
		return false, err
	}

	filled := false

	for _, o := range open {
		if o.TokenID != token {
			continue
		}

		reached := price.Add(s.set.Spread).LessThanOrEqual(o.Price)
		if o.Side == domain.SideSell {
			reached = price.Sub(s.set.Spread).GreaterThanOrEqual(o.Price)
		}

		if !reached {
			continue
		}

		had, _, _ := o.Totals()

		took, err := s.replay.Fill(ctx, o.ID, o.Shares.Sub(had))
		if err != nil {
			return filled, err
		}

		if took.IsPositive() {
			filled = true
			s.flags.add(domain.FlagAssumedFill, o.NodeID, fmt.Sprintf("A resting order filled as the historical price "+
				"and the assumed spread of %s¢ reached its price: there were no past trades to fill it.", cents(s.set.Spread)))
		}
	}

	return filled, nil
}

// stopFor says the clock should stop where it is: something happened to the workflow's
// orders that its Order activity runs on, outside a run.
func (s *sim) stopFor() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return !s.inRun && len(s.pending) > 0
}

// heard keeps what happened to the backtest's orders, for its Order activity, when the
// workflow has any.
func (s *sim) heard(e domain.OrderEvent) {
	if !slices.ContainsFunc(s.plan.triggers, func(t *trigger) bool { return t.orders }) {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.pending = append(s.pending, e)
}

// events runs the workflow's Order activity triggers on what happened to its orders, each
// at the clock, the oldest first, the events these runs bring after them.
func (s *sim) events(ctx context.Context) error {
	for !s.capped() {
		s.mu.Lock()

		if len(s.pending) == 0 {
			s.mu.Unlock()
			return nil
		}

		e := s.pending[0]
		s.pending = s.pending[1:]
		s.mu.Unlock()

		for _, tr := range s.plan.triggers {
			if !tr.orders {
				continue
			}

			out, ok, err := triggers.OrderActivityOutput(tr.params, e)
			if err != nil {
				return err
			}

			if !ok {
				continue
			}

			if err := s.execute(ctx, tr.node, out); err != nil {
				return err
			}

			if s.capped() {
				return nil
			}
		}
	}

	return nil
}
