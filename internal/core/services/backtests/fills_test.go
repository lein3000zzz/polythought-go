package backtests

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/telegram"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/trading"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
)

// trade is a past taker's trade, as the archive keeps it.
func trade(market domain.MarketID, token domain.TokenID, side domain.Side, price, size string, at time.Time) domain.Trade {
	return domain.Trade{
		MarketID: market, TokenID: token, Side: side, Price: d(price), Size: d(size), At: at,
		TxHash: "0x" + string(token) + at.Format("0102150405") + price,
	}
}

func buyOf(id domain.NodeID, token, price, dollars string) domain.NodeSpec {
	return domain.NodeSpec{ID: id, Type: trading.PlaceOrderType, Params: map[string]any{
		"from": trading.FromSettings, "tokenId": token, "side": "buy", "price": price, "dollars": dollars,
	}}
}

func TestBacktestOfAWeekAgainstPastTrades(t *testing.T) {
	w := newWorld(t)

	// m1 closes, Yes winning, on June 5 at noon; m2 never does, at 0.30.
	w.market.closes = time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)

	for day := range 7 {
		at := june1.Add(time.Duration(day) * 24 * time.Hour)
		w.market.trades = append(w.market.trades,
			// Before the order: not a trade that came after it.
			trade("m1", "yes", domain.SideBuy, "0.40", "100", at.Add(-time.Minute)),
			// Past its price, and a taker on the other side: neither fills a buy.
			trade("m1", "yes", domain.SideBuy, "0.55", "100", at.Add(time.Minute)),
			trade("m1", "yes", domain.SideSell, "0.38", "100", at.Add(90*time.Second)),
			// Within 5 minutes, at its price or better: it fills there.
			trade("m1", "yes", domain.SideBuy, "0.43", "100", at.Add(2*time.Minute)),
			// After the fill window: too late.
			trade("m1", "yes", domain.SideBuy, "0.30", "100", at.Add(10*time.Minute)),
			trade("m2", "up", domain.SideBuy, "0.31", "100", at.Add(3*time.Minute)),
		)
	}

	b := w.backtest(t, chain(daily(), buyOf("buyUp", "up", "0.50", "10"), buyOf("buy", "yes", "0.50", "10")), june1, june1.Add(7*day))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	s := b.Summary
	assert.Equal(t, 7, s.Runs)
	assert.Equal(t, 14, s.Orders)
	assert.Equal(t, 12, s.Fills, "Yes filled until its market closed, on the 5th; Up every day")
	assert.Equal(t, 1, s.Payouts, "Yes paid out as its market resolved")
	assert.False(t, flagged(s, domain.FlagAssumedFill, ""), "every fill was against a real trade")
	assert.False(t, flagged(s, domain.FlagNoTrades, ""))

	var yesShares, upShares, spent = d("0"), d("0"), d("0")

	for _, e := range w.runs.all() {
		for _, o := range e.Test.Account.Orders {
			if o.Type == domain.OrderSettle {
				assert.Equal(t, w.market.closes, o.CreatedAt, "paid out at its actual close")
				assert.True(t, d("1").Equal(o.Price), "Yes won: $1 a share")
				assert.True(t, yesShares.Equal(o.Shares), "every Yes share bought: %s of %s", o.Shares, yesShares)

				continue
			}

			if o.Status != domain.OrderFilled {
				assert.Equal(t, domain.NodeID("buy"), o.NodeID, "only Yes went unfilled, once its market closed")
				assert.Equal(t, domain.OrderRefused, o.Status, "its market closed then")

				continue
			}

			require.Len(t, o.Fills, 1)
			f := o.Fills[0]
			assert.Equal(t, o.CreatedAt.Add(2*time.Minute+time.Duration(boolInt(o.TokenID == "up"))*time.Minute), f.At,
				"filled at the trade's time")

			switch o.TokenID {
			case "yes":
				assert.True(t, d("0.43").Equal(f.Price), "at the trade's price, %s", f.Price)
				yesShares = yesShares.Add(f.Shares)
			case "up":
				assert.True(t, d("0.31").Equal(f.Price))
				upShares = upShares.Add(f.Shares)
			}

			spent = spent.Add(f.Dollars)
		}
	}

	assert.True(t, d("116.25").Equal(yesShares), "$10 at 0.43 is 23.25 shares, five days: %s", yesShares)

	// Cash: what it started with, less what it spent, and the Yes shares' $1 each.
	assert.True(t, d("1000").Sub(spent).Add(yesShares).Equal(s.Cash), "cash %s", s.Cash)

	// Up is still held at the end: valued at its last price, 0.30.
	assert.True(t, s.Cash.Add(upShares.Mul(d("0.30"))).Equal(s.EndEquity), "end equity %s", s.EndEquity)
}

func TestTwoOrdersDoNotShareOneTrade(t *testing.T) {
	w := newWorld(t)
	w.market.trades = []domain.Trade{trade("m1", "yes", domain.SideBuy, "0.40", "100", june1.Add(time.Minute))}

	shares := func(id domain.NodeID) domain.NodeSpec {
		return domain.NodeSpec{ID: id, Type: trading.PlaceOrderType, Params: map[string]any{
			"from": trading.FromSettings, "tokenId": "yes", "side": "buy", "price": "0.45", "shares": "60", "type": "FAK",
		}}
	}

	b := w.backtest(t, chain(daily(), shares("first"), shares("second")), june1, june1.Add(time.Hour))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	orders := w.runs.all()[0].Test.Account.Orders
	require.Len(t, orders, 2)

	got := map[domain.NodeID][]string{}
	for _, o := range orders {
		filled, _, _ := o.Totals()
		got[o.NodeID] = []string{string(o.Status), filled.String()}
	}

	assert.Equal(t, []string{"filled", "60"}, got["first"])
	assert.Equal(t, []string{"partial", "40"}, got["second"], "only what the first left of the trade")
}

func TestOrderActivityRunsOnTheBacktestsOwnFills(t *testing.T) {
	w := newWorld(t)
	w.market.price = func(domain.TokenID, time.Time) decimal.Decimal { return d("0.45") }

	// Three hours in, a seller goes through the resting bid at 0.40.
	w.market.trades = []domain.Trade{
		trade("m1", "yes", domain.SideBuy, "0.44", "50", june1.Add(time.Minute)),
		trade("m1", "yes", domain.SideSell, "0.38", "50", june1.Add(3*time.Hour)),
	}

	rest := domain.NodeSpec{ID: "rest", Type: trading.PlaceOrderType, Params: map[string]any{
		"from": trading.FromSettings, "tokenId": "yes", "side": "buy", "price": "0.40", "shares": "20", "type": "GTC",
	}}
	filled := domain.NodeSpec{ID: "filled", Type: triggers.OrderActivityType, Params: map[string]any{"events": []any{"filled"}}}
	tell := domain.NodeSpec{ID: "tell", Type: telegram.SendType, Params: map[string]any{"message": "Filled {{ order.id }}"}}

	wf := chain(daily(), rest)
	wf.Nodes = append(wf.Nodes, filled, tell)
	wf.Connections = append(wf.Connections, domain.Connection{From: "filled", FromPort: engine.DefaultPort, To: "tell", ToPort: engine.DefaultPort})

	b := w.backtest(t, wf, june1, june1.Add(12*time.Hour))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	runs := w.runs.all()
	require.Len(t, runs, 2, "the schedule's run, and Order activity's on its fill")

	placed := runs[0].Test.Account.Orders
	require.Len(t, placed, 1)
	assert.Equal(t, domain.OrderOpen, placed[0].Status, "nothing at 0.40 or better came: it rested")
	assert.False(t, placed[0].QueueAhead.Valid, "with no recorded depth")

	activity := runs[1]
	assert.Equal(t, domain.NodeID("filled"), activity.TriggeredBy)
	assert.Equal(t, june1.Add(3*time.Hour), activity.StartedAt, "at the trade that filled it, on the simulated clock")

	require.Len(t, activity.Test.Sent, 1, "its message kept, not sent")
	assert.Contains(t, string(activity.Test.Sent[0].Payload), string(placed[0].ID))
	assert.Empty(t, w.out.messages)

	require.Len(t, activity.Test.Account.Orders, 1, "the order the fill changed")
	o := activity.Test.Account.Orders[0]
	assert.Equal(t, domain.OrderFilled, o.Status)
	require.Len(t, o.Fills, 1)
	assert.True(t, d("0.40").Equal(o.Fills[0].Price), "at its own price, as a maker")
	assert.True(t, o.Fills[0].Fee.IsZero())

	assert.True(t, flagged(b.Summary, domain.FlagQueue, "rest"), "with no depth recorded, only a trade through its price filled it")
}

func TestRestingOrdersWithNoTradesFillAtThePrice(t *testing.T) {
	w := newWorld(t)
	w.market.archiveOff = true

	// 0.45 until six, then 0.37: a bid at 0.40 is reached once 0.37 plus the 2¢ spread is.
	w.market.price = func(_ domain.TokenID, at time.Time) decimal.Decimal {
		if at.Before(june1.Add(6 * time.Hour)) {
			return d("0.45")
		}

		return d("0.37")
	}

	rest := domain.NodeSpec{ID: "rest", Type: trading.PlaceOrderType, Params: map[string]any{
		"from": trading.FromSettings, "tokenId": "yes", "side": "buy", "price": "0.40", "shares": "20", "type": "GTD",
		"expiresAfter": "12h",
	}}

	b := w.backtest(t, chain(daily(), rest), june1, june1.Add(day))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	// It filled at six, at its own price: 20 shares for $8, worth 0.37 each at the end.
	assert.True(t, d("992").Equal(b.Summary.Cash), "cash %s", b.Summary.Cash)
	assert.True(t, d("999.4").Equal(b.Summary.EndEquity), "end equity %s", b.Summary.EndEquity)
	assert.Equal(t, 1, b.Summary.Fills)
	assert.True(t, flagged(b.Summary, domain.FlagAssumedFill, "rest"))
}

func TestGTDsExpireOnTheSimulatedClock(t *testing.T) {
	w := newWorld(t)
	w.market.price = func(domain.TokenID, time.Time) decimal.Decimal { return d("0.45") }

	rest := domain.NodeSpec{ID: "rest", Type: trading.PlaceOrderType, Params: map[string]any{
		"from": trading.FromSettings, "tokenId": "yes", "side": "buy", "price": "0.40", "shares": "20", "type": "GTD",
		"expiresAfter": "2h",
	}}
	expired := domain.NodeSpec{ID: "expired", Type: triggers.OrderActivityType, Params: map[string]any{"events": []any{"expired"}}}

	wf := chain(daily(), rest)
	wf.Nodes = append(wf.Nodes, expired, domain.NodeSpec{ID: "log", Type: "output.log"})
	wf.Connections = append(wf.Connections, domain.Connection{From: "expired", FromPort: engine.DefaultPort, To: "log", ToPort: engine.DefaultPort})

	b := w.backtest(t, wf, june1, june1.Add(6*time.Hour))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	runs := w.runs.all()
	require.Len(t, runs, 2)
	assert.Equal(t, june1.Add(2*time.Hour), runs[1].StartedAt, "it expired at its time")
	assert.Equal(t, domain.OrderExpired, runs[1].Test.Account.Orders[0].Status)
}

func TestOrderActivitySeesEveryFillOfAMoment(t *testing.T) {
	w := newWorld(t)
	w.market.price = func(domain.TokenID, time.Time) decimal.Decimal { return d("0.45") }

	// Two sellers in the same second, each through one resting bid.
	at := june1.Add(time.Hour)
	w.market.trades = []domain.Trade{
		trade("m1", "yes", domain.SideSell, "0.38", "20", at),
		trade("m1", "no", domain.SideBuy, "0.61", "20", at), // Yes sold at 0.39, as No's book mirrors it
	}

	rest := func(id domain.NodeID) domain.NodeSpec {
		return domain.NodeSpec{ID: id, Type: trading.PlaceOrderType, Params: map[string]any{
			"from": trading.FromSettings, "tokenId": "yes", "side": "buy", "price": "0.40", "shares": "20", "type": "GTC",
		}}
	}

	filled := domain.NodeSpec{ID: "filled", Type: triggers.OrderActivityType, Params: map[string]any{"events": []any{"filled"}}}

	wf := chain(daily(), rest("a"))
	wf.Nodes = append(wf.Nodes, rest("b"), filled, domain.NodeSpec{ID: "log", Type: "output.log"})
	wf.Connections = append(wf.Connections,
		domain.Connection{From: "every", FromPort: engine.DefaultPort, To: "b", ToPort: engine.DefaultPort},
		domain.Connection{From: "filled", FromPort: engine.DefaultPort, To: "log", ToPort: engine.DefaultPort})

	b := w.backtest(t, wf, june1, june1.Add(3*time.Hour))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	runs := w.runs.all()
	require.Len(t, runs, 3, "the schedule's, and one for each fill of that second")

	for _, r := range runs[1:] {
		assert.Equal(t, at, r.StartedAt)
	}

	assert.Equal(t, 2, b.Summary.Fills)
}
