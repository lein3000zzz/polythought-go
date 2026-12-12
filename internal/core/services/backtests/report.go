package backtests

import (
	"cmp"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
)

// What a backtest came to, worked out from what it kept as it ran: its equity as it went,
// its orders, and its runs. Each part is a function of those alone, so the report is the
// same whenever it is worked out.

var hundred = decimal.NewFromInt(100)

// maxBuckets is the most buckets a backtest's equity curve has: an hour each, up to 100
// days, and wider for a longer period.
const maxBuckets = 2400

// bucketFor is the width of the equity curve's buckets for a period: an hour, doubled
// until the period has no more than maxBuckets of them.
func bucketFor(span time.Duration) time.Duration {
	b := time.Hour
	for span > b*maxBuckets {
		b *= 2
	}

	return b
}

// curve keeps a backtest's equity as it goes, bounded: of the valuations in each bucket of
// its simulated time, the last, and the highest and lowest where they are others. Its
// worst drawdown is then the one over every valuation, and it keeps at most three points a
// bucket.
type curve struct {
	start  time.Time
	bucket time.Duration
	done   []domain.EquityPoint // the buckets that ended, in time order

	cur          int64 // the bucket now; -1 before the first valuation
	seq          int
	hi, lo, last kept
}

// kept is a valuation, with when it came among those of its bucket.
type kept struct {
	p   domain.EquityPoint
	seq int
}

func newCurve(start time.Time, span time.Duration) *curve {
	return &curve{start: start, bucket: bucketFor(span), cur: -1}
}

// add keeps a valuation. One before the bucket now counts in it: the clock never goes
// back.
func (c *curve) add(p domain.EquityPoint) {
	i := max(int64(p.At.Sub(c.start)/c.bucket), c.cur)
	c.seq++
	k := kept{p: p, seq: c.seq}

	if i > c.cur {
		if c.cur >= 0 {
			c.done = append(c.done, c.bucketPoints()...)
		}

		c.cur, c.hi, c.lo, c.last = i, k, k, k

		return
	}

	// Of equal highs the latest, of equal lows the earliest: a drawdown runs from the last
	// high before it to the first low of its bottom.
	if !p.Equity.LessThan(c.hi.p.Equity) {
		c.hi = k
	}

	if p.Equity.LessThan(c.lo.p.Equity) {
		c.lo = k
	}

	c.last = k
}

// bucketPoints are the bucket now's points, in time order: of those at one time, the one
// that came last.
func (c *curve) bucketPoints() []domain.EquityPoint {
	ks := []kept{c.hi, c.lo, c.last}
	slices.SortStableFunc(ks, func(a, b kept) int { return cmp.Or(a.p.At.Compare(b.p.At), cmp.Compare(a.seq, b.seq)) })

	out := make([]domain.EquityPoint, 0, len(ks))

	for i, k := range ks {
		if i+1 < len(ks) && ks[i+1].p.At.Equal(k.p.At) {
			continue
		}

		if len(out) > 0 && out[len(out)-1] == k.p {
			continue
		}

		out = append(out, k.p)
	}

	return out
}

// finished are the points of the buckets that ended, which no later valuation changes.
func (c *curve) finished() []domain.EquityPoint {
	return slices.Clone(c.done)
}

// points are every point so far, the bucket now's included.
func (c *curve) points() []domain.EquityPoint {
	if c.cur < 0 {
		return slices.Clone(c.done)
	}

	return append(slices.Clone(c.done), c.bucketPoints()...)
}

// next is the first bucket's edge after t.
func (c *curve) next(t time.Time) time.Time {
	n := int64(t.Sub(c.start)/c.bucket) + 1
	if t.Before(c.start) {
		n = 0
	}

	return c.start.Add(time.Duration(n) * c.bucket)
}

// drawdownOf is the deepest fall of equity from a high, over the points in time order: in
// dollars, and in percent of the high; from the high's time to the low's, and to when
// equity got back to the high, zero if it never did. Zero for no fall.
func drawdownOf(points []domain.EquityPoint) domain.Drawdown {
	var worst domain.Drawdown

	if len(points) == 0 {
		return worst
	}

	high := points[0]

	for _, p := range points[1:] {
		if !p.Equity.LessThan(high.Equity) {
			// Back up to the worst one's high, from its bottom.
			if worst.Dollars.IsPositive() && worst.End.IsZero() && high.At.Equal(worst.Start) {
				worst.End = p.At
			}

			high = p

			continue
		}

		if fall := high.Equity.Sub(p.Equity); fall.GreaterThan(worst.Dollars) {
			worst = domain.Drawdown{
				Dollars: fall, High: high.Equity, Low: p.Equity, Start: high.At, Bottom: p.At,
			}

			if high.Equity.IsPositive() {
				worst.Percent = fall.Mul(hundred).DivRound(high.Equity, 4)
			}
		}
	}

	return worst
}

// position is a trade still open, as the book works it out.
type position struct {
	trade  int             // its index among the trades
	shares decimal.Decimal // held
	cost   decimal.Decimal // what the shares held cost, by their average cost
}

// booked is a trade, with what of its profit and loss its sales made and what its shares
// held were worth over their cost at the end.
type booked struct {
	domain.BacktestTrade
	realized   decimal.Decimal
	unrealized decimal.Decimal
}

// book is what a backtest's orders came to, as trades.
type book struct {
	trades     []booked
	realized   decimal.Decimal
	unrealized decimal.Decimal
	fees       decimal.Decimal
	exposure   domain.Exposure // its Percent unset
}

// filled is a fill of an order, at when it happened.
type filled struct {
	order *domain.PlacedOrder
	fill  domain.OrderFill
	at    time.Time
}

// tradesOf works out a backtest's trades from its orders' fills, in the order they
// happened. A trade is a position in one outcome of a market: a buy with nothing held
// opens it, more buys add to it, sales take from it at its average cost, and it closes
// once nothing is held, by a sale or a payout. What is still held at the end counts at its
// last price then, in prices; one with none counts at nothing, as the end equity does.
func tradesOf(orders []domain.PlacedOrder, prices map[domain.TokenID]decimal.Decimal) book {
	var fills []filled

	for i := range orders {
		o := &orders[i]

		for _, f := range o.Fills {
			if f.Status == domain.FillFailed || !f.Shares.IsPositive() {
				continue
			}

			fills = append(fills, filled{order: o, fill: f, at: cmp.Or(f.At, o.CreatedAt)})
		}
	}

	// Stable: fills of one time keep their orders' order, and each order its fills'.
	slices.SortStableFunc(fills, func(a, b filled) int { return a.at.Compare(b.at) })

	var (
		b       book
		open    = map[domain.TokenID]*position{}
		atCost  decimal.Decimal // what every open position cost
		closing = func(o *domain.PlacedOrder) string {
			if o.Type == domain.OrderSettle {
				return domain.ClosedByPayout
			}

			return domain.ClosedBySale
		}
	)

	for _, f := range fills {
		o, shares, fee := f.order, f.fill.Shares, f.fill.Fee
		b.fees = b.fees.Add(fee)

		pos := open[o.TokenID]

		if o.Side == domain.SideBuy {
			if pos == nil {
				b.trades = append(b.trades, booked{BacktestTrade: domain.BacktestTrade{
					MarketID: o.MarketID, TokenID: o.TokenID, Opened: f.at,
				}})
				pos = &position{trade: len(b.trades) - 1}
				open[o.TokenID] = pos
			}

			cost := f.fill.Dollars.Add(fee)
			t := &b.trades[pos.trade]
			t.Bought, t.Cost, t.Fees = t.Bought.Add(shares), t.Cost.Add(cost), t.Fees.Add(fee)
			pos.shares, pos.cost = pos.shares.Add(shares), pos.cost.Add(cost)
			atCost = atCost.Add(cost)

			if atCost.GreaterThan(b.exposure.Dollars) {
				b.exposure = domain.Exposure{Dollars: atCost, At: f.at}
			}

			continue
		}

		if pos == nil {
			continue // nothing held to sell: the ledger never lets it come to this
		}

		sold := decimal.Min(shares, pos.shares)
		basis := pos.cost

		if sold.LessThan(pos.shares) {
			basis = pos.cost.Mul(sold).DivRound(pos.shares, 12)
		}

		proceeds := f.fill.Dollars.Sub(fee)
		t := &b.trades[pos.trade]
		t.Sold, t.Proceeds, t.Fees = t.Sold.Add(shares), t.Proceeds.Add(proceeds), t.Fees.Add(fee)
		t.realized = t.realized.Add(proceeds.Sub(basis))
		b.realized = b.realized.Add(proceeds.Sub(basis))
		pos.shares, pos.cost = pos.shares.Sub(sold), pos.cost.Sub(basis)
		atCost = atCost.Sub(basis)

		if !pos.shares.IsPositive() {
			t.Closed, t.ClosedBy, t.PnL = f.at, closing(o), t.Proceeds.Sub(t.Cost)
			delete(open, o.TokenID)
		}
	}

	for token, pos := range open {
		t := &b.trades[pos.trade]
		t.Held = pos.shares
		t.Value = pos.shares.Mul(prices[token])
		t.unrealized = t.Value.Sub(pos.cost)
		t.PnL = t.Proceeds.Add(t.Value).Sub(t.Cost)
		b.unrealized = b.unrealized.Add(t.unrealized)
	}

	return b
}

// statsOf counts trades: those closed, with a gain and with a loss, and those open.
func statsOf(trades []booked) domain.TradeStats {
	var (
		s          domain.TradeStats
		gain, loss decimal.Decimal
	)

	for _, t := range trades {
		switch {
		case t.Open():
			s.Open++
			s.OpenPnL = s.OpenPnL.Add(t.PnL)
		case t.PnL.IsPositive():
			s.Closed++
			s.Wins++
			gain = gain.Add(t.PnL)
		case t.PnL.IsNegative():
			s.Closed++
			s.Losses++
			loss = loss.Add(t.PnL)
		default:
			s.Closed++
		}
	}

	if s.Closed > 0 {
		s.WinRate = decimal.NewFromInt(int64(s.Wins)).Mul(hundred).DivRound(decimal.NewFromInt(int64(s.Closed)), 2)
	}

	if s.Wins > 0 {
		s.AvgWin = gain.DivRound(decimal.NewFromInt(int64(s.Wins)), 6)
	}

	if s.Losses > 0 {
		s.AvgLoss = loss.DivRound(decimal.NewFromInt(int64(s.Losses)), 6)
	}

	return s
}

// marketsOf is the trades' profit and loss by market, the largest gain or loss first.
func marketsOf(trades []booked) []domain.MarketResult {
	by := map[domain.MarketID]*domain.MarketResult{}

	var out []*domain.MarketResult

	for _, t := range trades {
		m := by[t.MarketID]
		if m == nil {
			m = &domain.MarketResult{MarketID: t.MarketID, Question: t.Question}
			by[t.MarketID] = m
			out = append(out, m)
		}

		m.Trades++
		if t.Open() {
			m.Open++
		}

		if m.Question == "" {
			m.Question = t.Question
		}

		m.Bought = m.Bought.Add(t.Cost)
		m.Fees = m.Fees.Add(t.Fees)
		m.Realized = m.Realized.Add(t.realized)
		m.Unrealized = m.Unrealized.Add(t.unrealized)
		m.PnL = m.PnL.Add(t.PnL)
	}

	slices.SortStableFunc(out, func(a, b *domain.MarketResult) int {
		return cmp.Or(b.PnL.Abs().Cmp(a.PnL.Abs()), cmp.Compare(a.MarketID, b.MarketID))
	})

	results := make([]domain.MarketResult, len(out))
	for i, m := range out {
		results[i] = *m
	}

	return results
}

// tally counts a backtest's runs by how they ended, and what they would have sent.
type tally struct {
	runs domain.RunTally
	sent map[sentKey]int
}

type sentKey struct {
	node domain.NodeID
	kind string
}

// add counts a run: skip are the nodes the backtest skips.
func (t *tally) add(e domain.Execution, skip []domain.NodeID) {
	t.runs.Total++

	switch e.Status {
	case domain.ExecutionSucceeded:
		t.runs.Succeeded++
	case domain.ExecutionFailed:
		t.runs.Failed++
	case domain.ExecutionCancelled:
		t.runs.Cancelled++
	}

	skipped := 0

	for _, r := range e.Runs {
		// A skipped node is recorded as having gone through, its items unchanged; one no
		// item reached is recorded as skipped, and was never asked to run.
		if r.Status == domain.NodeRunSucceeded && slices.Contains(skip, r.NodeID) {
			skipped++
		}
	}

	if skipped > 0 {
		t.runs.Skipped++
		t.runs.SkippedNodes += skipped
	}

	if e.Test == nil {
		return
	}

	for _, s := range e.Test.Sent {
		if t.sent == nil {
			t.sent = map[sentKey]int{}
		}

		t.sent[sentKey{s.NodeID, s.Kind}]++
	}
}

// sentList is what the runs would have sent, counted by node and kind, the most first.
func (t *tally) sentList() []domain.SentTally {
	out := make([]domain.SentTally, 0, len(t.sent))
	for k, n := range t.sent {
		out = append(out, domain.SentTally{NodeID: k.node, Kind: k.kind, Count: n})
	}

	slices.SortFunc(out, func(a, b domain.SentTally) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.NodeID, b.NodeID), cmp.Compare(a.Kind, b.Kind))
	})

	return out
}

// skippedNodes are the nodes of a workflow a backtest skips, as set to.
func skippedNodes(w domain.Workflow) []domain.NodeID {
	var out []domain.NodeID

	for _, n := range w.Nodes {
		if v, _ := n.Params[engine.InBacktests].(string); v == engine.BacktestSkip {
			out = append(out, n.ID)
		}
	}

	return out
}

// names says a market's question, and an outcome's label, where known.
type names func(market domain.MarketID, token domain.TokenID) (question, outcome string)

// reportInput is what a backtest's report is worked out from.
type reportInput struct {
	startCash decimal.Decimal
	endEquity decimal.Decimal
	orders    []domain.PlacedOrder
	// prices are the last prices known at the end of the tokens still held.
	prices map[domain.TokenID]decimal.Decimal
	points []domain.EquityPoint
	tally  *tally
	names  names
}

// buildReport works out a backtest's report.
func buildReport(in reportInput) domain.BacktestReport {
	b := tradesOf(in.orders, in.prices)

	if in.names != nil {
		for i := range b.trades {
			t := &b.trades[i]
			t.Question, t.Outcome = in.names(t.MarketID, t.TokenID)
		}
	}

	r := domain.BacktestReport{
		PnL: domain.BacktestPnL{
			Total: in.endEquity.Sub(in.startCash), Realized: b.realized, Unrealized: b.unrealized, Fees: b.fees,
		},
		Drawdown:   drawdownOf(in.points),
		TradeStats: statsOf(b.trades),
		Markets:    marketsOf(b.trades),
		Exposure:   b.exposure,
		OrdersKept: min(len(in.orders), domain.MaxReportOrders),
	}

	if in.startCash.IsPositive() {
		r.PnL.Return = r.PnL.Total.Mul(hundred).DivRound(in.startCash, 4)
		r.Exposure.Percent = r.Exposure.Dollars.Mul(hundred).DivRound(in.startCash, 4)
	}

	r.Trades = make([]domain.BacktestTrade, 0, min(len(b.trades), domain.MaxReportTrades))
	for _, t := range b.trades[:min(len(b.trades), domain.MaxReportTrades)] {
		r.Trades = append(r.Trades, t.BacktestTrade)
	}

	if in.tally != nil {
		r.Runs, r.Sent = in.tally.runs, in.tally.sentList()
	}

	return r
}
