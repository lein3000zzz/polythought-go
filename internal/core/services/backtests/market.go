package backtests

import (
	"context"
	"fmt"
	"time"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
)

var _ trading.PaperMarket = (*market)(nil)

// market is where a backtest's paper orders fill: the past at its clock. Each fill rule is
// meant to fill no better than the market could have.
type market struct{ s *sim }

// shareDecimals is what the CLOB takes of shares.
const shareDecimals = 2

// Take fills a marketable order at its time. Against the real trades that came within the
// fill window after it, where the trade archive holds them: only those at or better than
// its price, each no further than its size, and none another order took. Without them,
// against the best bid or ask Polythought recorded then, where it did, no more than the
// shares recorded there; else at the historical price plus the assumed spread for a buy,
// or less it for a sell. Those two are flagged.
func (m *market) Take(ctx context.Context, o domain.PlacedOrder, fees domain.FeeSchedule) ([]domain.OrderFill, domain.OrderStatus, string, error) {
	t := o.CreatedAt

	trades, held, err := m.s.tradesIn(ctx, o.MarketID, t, t.Add(m.s.set.FillWindow))
	if err != nil {
		return nil, "", "", err
	}

	if held {
		fills, status, reason := m.againstTrades(ctx, o, trades, fees)
		return fills, status, reason, nil
	}

	q, ok, err := m.s.quote(ctx, o.TokenID, t)
	if err != nil {
		return nil, "", "", err
	}

	if ok {
		level := q.Ask
		if o.Side == domain.SideSell {
			level = q.Bid
		}

		if !level.Price.IsPositive() {
			return nil, domain.OrderUnfilled, "the book recorded then had nothing on its side", nil
		}

		m.s.flag(ctx, domain.FlagRecordedFill, "Filled against the best bid or ask Polythought recorded then; what lay "+
			"deeper was not recorded.")

		return takeAt(o, level.Price, level.Size, fees, t, "the best price recorded then")
	}

	pt, ok, err := m.s.d.deps.Prices.At(ctx, o.TokenID, m.s.grain, t)
	if err != nil {
		return nil, "", "", err
	}

	if !ok {
		return nil, domain.OrderUnfilled, fmt.Sprintf("no price for it at %s", t.UTC().Format(time.RFC3339)), nil
	}

	bid, ask := spreadAround(pt.Price, m.s.set.Spread, m.s.tick(ctx, o.TokenID))

	price := ask
	if o.Side == domain.SideSell {
		price = bid
	}

	if !price.IsPositive() {
		return nil, domain.OrderUnfilled, "the historical price and the assumed spread leave no price on its side", nil
	}

	m.s.flag(ctx, domain.FlagAssumedFill, fmt.Sprintf("Filled at the historical price plus the assumed spread of %s¢ "+
		"for a buy, or less it for a sell: there was nothing to fill against.", cents(m.s.set.Spread)))

	return takeAt(o, price, decimal.Zero, fees, t, "the historical price and the assumed spread")
}

// Ahead is what rests ahead of an order at its price: the shares Polythought recorded at the
// best price on its side, when it rests there; none when it betters it. Deeper than the
// best, or with nothing recorded, it is not known, and only trades through its price fill
// it.
func (m *market) Ahead(ctx context.Context, o domain.PlacedOrder) (decimal.NullDecimal, error) {
	q, ok, err := m.s.quote(ctx, o.TokenID, o.CreatedAt)
	if err != nil || !ok {
		m.s.flag(ctx, domain.FlagQueue, "A resting order with no recorded depth at its price fills only on trades "+
			"through its price.")

		return decimal.NullDecimal{}, err
	}

	best := q.Bid
	better := func(a, b decimal.Decimal) bool { return a.GreaterThan(b) }

	if o.Side == domain.SideSell {
		best, better = q.Ask, func(a, b decimal.Decimal) bool { return a.LessThan(b) }
	}

	switch {
	case !best.Price.IsPositive() || better(o.Price, best.Price):
		return decimal.NewNullDecimal(decimal.Zero), nil
	case o.Price.Equal(best.Price) && best.Size.IsPositive():
		return decimal.NewNullDecimal(best.Size), nil
	}

	m.s.flag(ctx, domain.FlagQueue, "A resting order with no recorded depth at its price fills only on trades through "+
		"its price.")

	return decimal.NullDecimal{}, nil
}

// takeAt fills an order at one price, if it is within its limit: the shares it asks for, or
// those its dollars buy, no more than most when most is positive. A FOK fills wholly or not
// at all. The fill pays the market's taker fee.
func takeAt(o domain.PlacedOrder, price, most decimal.Decimal, fees domain.FeeSchedule, at time.Time, where string) ([]domain.OrderFill, domain.OrderStatus, string, error) {
	within := price.LessThanOrEqual(o.Price)
	if o.Side == domain.SideSell {
		within = price.GreaterThanOrEqual(o.Price)
	}

	if !within {
		return nil, domain.OrderUnfilled, fmt.Sprintf("%s, %s, was past its price", where, price), nil
	}

	want := o.Shares
	if want.IsZero() { // a buy of dollars: the shares they buy here
		want = o.Dollars.Div(price).RoundDown(shareDecimals)
	}

	take := want
	if most.IsPositive() && most.LessThan(take) {
		take = most.RoundDown(shareDecimals)
	}

	switch {
	case !take.IsPositive():
		return nil, domain.OrderUnfilled, fmt.Sprintf("%s had nothing to fill it", where), nil
	case take.LessThan(want) && o.Type == domain.OrderFOK:
		return nil, domain.OrderUnfilled, fmt.Sprintf("%s could not fill it wholly", where), nil
	}

	fill := domain.OrderFill{Price: price, Shares: take, Dollars: take.Mul(price), Fee: trading.TakerFee(take, price, fees), At: at}

	if take.LessThan(want) {
		return []domain.OrderFill{fill}, domain.OrderPartial, fmt.Sprintf("%s filled part of it; the rest was cancelled", where), nil
	}

	return []domain.OrderFill{fill}, domain.OrderFilled, "", nil
}

// againstTrades fills a marketable order against the real trades that came after it, in the
// order they came: each one whose taker was on the order's side, a buy lifting asks or a
// sell hitting bids, at or better than its price, at that trade's price, no further than
// what of the trade no other order took. A FOK fills wholly or not at all. Each fill pays
// the taker fee.
func (m *market) againstTrades(ctx context.Context, o domain.PlacedOrder, trades []domain.Trade, fees domain.FeeSchedule) ([]domain.OrderFill, domain.OrderStatus, string) {
	other := m.s.otherToken(ctx, o.MarketID, o.TokenID)

	shares, dollars := o.Shares, o.Dollars

	var (
		fills []domain.OrderFill
		took  []domain.Trade
		last  decimal.Decimal
	)

	for _, tr := range trades {
		if shares.IsZero() && dollars.IsZero() {
			break
		}

		price, side, ok := asOn(o.TokenID, other, tr)
		within := price.LessThanOrEqual(o.Price)

		if o.Side == domain.SideSell {
			within = price.GreaterThanOrEqual(o.Price)
		}

		if !ok || side != o.Side || !within || tr.At.Before(o.CreatedAt) {
			continue
		}

		want := shares
		if want.IsZero() { // a buy of dollars: the shares they buy here
			want = dollars.Div(price).RoundDown(shareDecimals)
		}

		take := decimal.Min(want, m.s.left(tr)).RoundDown(shareDecimals)
		if !take.IsPositive() {
			continue
		}

		cost := take.Mul(price)
		fills = append(fills, domain.OrderFill{Price: price, Shares: take, Dollars: cost, Fee: trading.TakerFee(take, price, fees), At: tr.At})
		took = append(took, tr)
		last = price

		if o.Shares.IsPositive() {
			shares = shares.Sub(take)
		} else {
			dollars = dollars.Sub(cost)
		}
	}

	whole := o.Shares.IsPositive() && shares.IsZero() ||
		o.Dollars.IsPositive() && last.IsPositive() && dollars.LessThan(last.Mul(hundredth))

	none := fmt.Sprintf("no trade at or better than its price came within %s after it", m.s.set.FillWindow)

	switch {
	case whole:
	case o.Type == domain.OrderFOK && len(fills) > 0:
		return nil, domain.OrderUnfilled, "the trades within " + m.s.set.FillWindow.String() + " after it could not fill it wholly"
	case len(fills) == 0:
		return nil, domain.OrderUnfilled, none
	}

	// Taken, the trades' sizes are no longer there for another order.
	for i, tr := range took {
		m.s.take(tr, fills[i].Shares)
	}

	if !whole {
		return fills, domain.OrderPartial, "the trades within " + m.s.set.FillWindow.String() + " after it filled part of it; the rest was cancelled"
	}

	return fills, domain.OrderFilled, ""
}
