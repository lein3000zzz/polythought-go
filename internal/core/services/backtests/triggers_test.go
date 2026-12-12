package backtests

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/trading"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// whale is the trader the tests follow.
const whale domain.WalletAddress = "0x1111111111111111111111111111111111111111"

func follow(params map[string]any) domain.NodeSpec {
	p := map[string]any{"traders": []any{map[string]any{"label": "Whale", "address": string(whale), "on": true}}}
	for k, v := range params {
		p[k] = v
	}

	return domain.NodeSpec{ID: "whale", Type: triggers.WalletActivityType, Params: p}
}

func watch(id domain.NodeID, batch string, on ...string) domain.NodeSpec {
	kinds := make([]any, len(on))
	for i, k := range on {
		kinds[i] = k
	}

	return domain.NodeSpec{ID: id, Type: triggers.MarketType, Params: map[string]any{
		"tokens": []any{"yes"}, "on": kinds, "batch": batch,
	}}
}

func logNode(id domain.NodeID) domain.NodeSpec {
	return domain.NodeSpec{ID: id, Type: "output.log"}
}

// emitted are the items a run's trigger started it with.
func emitted(t *testing.T, e domain.Execution) []map[string]any {
	t.Helper()

	var out []map[string]any

	for _, r := range e.Runs {
		if r.NodeID != e.TriggeredBy {
			continue
		}

		for _, s := range r.Samples[engine.DefaultPort] {
			var m map[string]any
			require.NoError(t, json.Unmarshal(s.JSON, &m))
			out = append(out, m)
		}
	}

	return out
}

func at(t *testing.T, item map[string]any) time.Time {
	t.Helper()

	got, err := time.Parse(time.RFC3339Nano, item["at"].(string))
	require.NoError(t, err)

	return got
}

func TestWalletActivityFiresOnTheTradersPastTrades(t *testing.T) {
	w := newWorld(t)

	t1, t2, t3, t5 := june1.Add(time.Hour), june1.Add(2*time.Hour), june1.Add(3*time.Hour), june1.Add(5*time.Hour)
	w.traders.fills = []domain.Trade{
		fill(whale, "0xold", "yes", domain.SideBuy, "0.30", "100", june1.Add(-day)), // before the period
		// One transaction's two fills: one trade, as the hub sums them.
		fill(whale, "0xaa", "yes", domain.SideBuy, "0.40", "10", t1),
		fill(whale, "0xaa", "yes", domain.SideBuy, "0.43", "20", t1),
		fill(whale, "0xbb", "yes", domain.SideSell, "0.45", "5", t2), // a side it does not follow
		fill(whale, "0xcc", "yes", domain.SideBuy, "0.40", "1", t3),  // under its least dollars
		// Two trades of one moment: one run.
		fill(whale, "0xdd", "yes", domain.SideBuy, "0.50", "4", t5),
		fill(whale, "0xee", "no", domain.SideBuy, "0.50", "6", t5),
	}

	b := w.backtest(t, chain(follow(map[string]any{"sides": []any{"buy"}, "least": "1"}), logNode("log")), june1, june1.Add(day))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	runs := w.runs.all()
	require.Len(t, runs, 2)

	first := runs[0]
	assert.Equal(t, domain.NodeID("whale"), first.TriggeredBy)
	assert.Equal(t, t1.Add(2*time.Second), first.StartedAt, "two seconds after the trade, as live")

	items := emitted(t, first)
	require.Len(t, items, 1, "its two fills summed into one trade")
	assert.Equal(t, "30", items[0]["shares"])
	assert.Equal(t, "0.42", items[0]["price"], "their average price")
	assert.Equal(t, "12.6", items[0]["dollars"])
	assert.EqualValues(t, 2, items[0]["fills"])
	assert.Equal(t, "0xaa", items[0]["txHash"])
	assert.Equal(t, t1, at(t, items[0]), "the item says when it happened")
	assert.Equal(t, "Whale", items[0]["trader"].(map[string]any)["label"])
	assert.Nil(t, items[0]["role"], "the Data API does not say who took")

	second := runs[1]
	assert.Equal(t, t5.Add(2*time.Second), second.StartedAt)
	assert.Len(t, emitted(t, second), 2, "both trades of the moment, in one run")

	for _, e := range runs {
		assert.Equal(t, domain.ExecutionSucceeded, e.Status, e.Error)
	}
}

func TestCopySizingFromRebuiltPositions(t *testing.T) {
	w := newWorld(t)

	// The whale held 100 before the period, bought 100 more an hour in, and two hours later
	// sold 100 of their 200: half.
	buyAt, sellAt := june1.Add(time.Hour), june1.Add(3*time.Hour)
	w.traders.fills = []domain.Trade{
		fill(whale, "0xp1", "yes", domain.SideBuy, "0.30", "100", june1.Add(-2*day)),
		fill(whale, "0xa1", "yes", domain.SideBuy, "0.40", "100", buyAt),
		fill(whale, "0xs1", "yes", domain.SideSell, "0.45", "100", sellAt),
	}

	// What really traded after each, for the copies to fill against. The whale's own trades,
	// at their second, are not among what a copy fills against.
	w.market.trades = []domain.Trade{
		trade("m1", "yes", domain.SideBuy, "0.40", "100", buyAt),
		trade("m1", "yes", domain.SideBuy, "0.41", "100", buyAt.Add(30*time.Second)),
		trade("m1", "yes", domain.SideSell, "0.45", "100", sellAt),
		trade("m1", "yes", domain.SideSell, "0.44", "100", sellAt.Add(time.Minute)),
	}

	size := domain.NodeSpec{ID: "size", Type: trading.CopySizeType, Params: map[string]any{"sizing": "fixed", "dollars": "10"}}
	place := domain.NodeSpec{ID: "place", Type: trading.PlaceOrderType, Params: map[string]any{}}

	b := w.backtest(t, chain(follow(nil), size, place), june1, june1.Add(day))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	runs := w.runs.all()
	require.Len(t, runs, 2)

	bought := runs[0].Test.Account.Orders
	require.Len(t, bought, 1, "the copy of the buy")
	require.Equal(t, domain.OrderFilled, bought[0].Status, bought[0].Reason)
	assert.Equal(t, domain.SideBuy, bought[0].Side)
	assert.True(t, d("0.41").Equal(bought[0].Fills[0].Price), "against the trade after it, not the whale's own: %s", bought[0].Fills[0].Price)

	held, _, _ := bought[0].Totals()
	assert.True(t, d("24.39").Equal(held), "$10 at 0.41: %s", held)

	sold := runs[1].Test.Account.Orders
	require.Len(t, sold, 1, "the copy of the sell")
	require.Equal(t, domain.OrderFilled, sold[0].Status, sold[0].Reason)
	assert.Equal(t, domain.SideSell, sold[0].Side)
	assert.True(t, d("12.19").Equal(sold[0].Shares), "half of the copy, as they sold half: %s", sold[0].Shares)
	assert.True(t, d("0.44").Equal(sold[0].Fills[0].Price))

	assert.True(t, flagged(b.Summary, domain.FlagReconstructed, "size"), "their positions were rebuilt, and that is flagged")
	assert.Zero(t, w.today.read, "their positions today were never read")
}

func TestPositionsAreRebuiltAsOfTheClock(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)

	w.traders.fills = []domain.Trade{
		fill(whale, "0xp1", "yes", domain.SideBuy, "0.20", "50", june1.Add(-3*day)),
		fill(whale, "0xp2", "yes", domain.SideBuy, "0.40", "50", june1.Add(-2*day)),
		fill(whale, "0xa1", "yes", domain.SideSell, "0.50", "40", june1.Add(time.Hour)),
		fill(whale, "0xa2", "no", domain.SideSell, "0.70", "10", june1.Add(2*time.Hour)), // never bought: a split, say
		fill(whale, "0xa3", "yes", domain.SideBuy, "0.60", "30", june1.Add(3*time.Hour)),
	}

	s := w.simAt(t, june1)
	p := &past{s: s}

	s.clock.set(june1.Add(90 * time.Minute))

	page, err := p.Positions(ctx, ports.PositionFilter{Wallet: whale})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)

	pos := page.Items[0]
	assert.Equal(t, domain.TokenID("yes"), pos.TokenID)
	assert.True(t, d("60").Equal(pos.Size), "100 bought, 40 sold by then; the buy at three hours not yet: %s", pos.Size)
	assert.True(t, d("0.3").Equal(pos.AvgPrice), "%s", pos.AvgPrice)
	assert.True(t, d("8").Equal(pos.RealizedPnL), "40 sold at 0.50 that cost 0.30: %s", pos.RealizedPnL)
	assert.True(t, d("0.40").Equal(pos.CurrentPrice), "at the price known then")

	flags := &domain.BacktestSummary{Flags: s.flags.all()}
	assert.True(t, flagged(flags, domain.FlagReconstructed, ""))

	s.clock.set(june1.Add(4 * time.Hour))

	page, err = p.Positions(ctx, ports.PositionFilter{Wallet: whale, MarketIDs: []domain.MarketID{"m1"}})
	require.NoError(t, err)
	require.Len(t, page.Items, 1, "No sold out of nothing shows no position")
	assert.True(t, d("90").Equal(page.Items[0].Size))

	texts := ""
	for _, f := range s.flags.all() {
		texts += f.Text
	}

	assert.Contains(t, texts, "sold more of some outcome than their trades show them buying")

	page, err = p.Positions(ctx, ports.PositionFilter{Wallet: whale, MarketIDs: []domain.MarketID{"m2"}})
	require.NoError(t, err)
	assert.Empty(t, page.Items, "none in another market")
}

func TestPositionsReadTooFarBackAreFlagged(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.traders.page = 1

	for i := range maxHeldPages + 5 {
		w.traders.fills = append(w.traders.fills,
			fill(whale, "0xp", "yes", domain.SideBuy, "0.30", "1", june1.Add(-time.Duration(i+1)*time.Minute)))
	}

	s := w.simAt(t, june1)
	page, err := (&past{s: s}).Positions(ctx, ports.PositionFilter{Wallet: whale})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.True(t, decimal.NewFromInt(maxHeldPages).Equal(page.Items[0].Size), "as far back as it reads: %s", page.Items[0].Size)

	found := false
	for _, f := range s.flags.all() {
		found = found || f.Kind == domain.FlagReconstructed && strings.Contains(f.Text, "Nor do their trades before")
	}

	assert.True(t, found, "and says it did not read them all")
	back := 0
	for _, f := range w.traders.asked {
		if f.Since.IsZero() {
			back++
		}
	}

	assert.Equal(t, maxHeldPages, back, "no further back than it reads")
}

func TestMarketActivityTradesFromTheArchive(t *testing.T) {
	w := newWorld(t)

	w.market.trades = []domain.Trade{
		trade("m1", "yes", domain.SideBuy, "0.41", "10", june1.Add(10*time.Second)),
		trade("m1", "yes", domain.SideSell, "0.40", "5", june1.Add(20*time.Second)),
		trade("m1", "no", domain.SideBuy, "0.60", "7", june1.Add(30*time.Second)), // not a token it watches
		trade("m1", "yes", domain.SideBuy, "0.42", "3", june1.Add(90*time.Second)),
	}

	b := w.backtest(t, chain(watch("market", "1m", "trade"), logNode("log")), june1, june1.Add(time.Hour))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	runs := w.runs.all()
	require.Len(t, runs, 2, "a run a batch window with trades in it")

	assert.Equal(t, june1.Add(time.Minute), runs[0].StartedAt, "at the end of its window")

	items := emitted(t, runs[0])
	require.Len(t, items, 2, "the window's trades of Yes")
	assert.Equal(t, "trade", items[0]["kind"])
	assert.Equal(t, "yes", items[0]["tokenId"])
	assert.Equal(t, "buy", items[0]["side"])
	assert.Equal(t, "0.41", items[0]["price"])
	assert.Equal(t, "sell", items[1]["side"])

	assert.Equal(t, june1.Add(2*time.Minute), runs[1].StartedAt)
	assert.Len(t, emitted(t, runs[1]), 1)
}

func TestMarketActivityBatchesInSimulatedTime(t *testing.T) {
	w := newWorld(t)

	w.market.trades = []domain.Trade{
		trade("m1", "yes", domain.SideBuy, "0.41", "1", june1.Add(10*time.Second)),
		trade("m1", "yes", domain.SideBuy, "0.41", "2", june1.Add(4*time.Minute)),
		trade("m1", "yes", domain.SideBuy, "0.41", "3", june1.Add(5*time.Minute)), // the next window's first moment
		trade("m1", "yes", domain.SideBuy, "0.41", "4", june1.Add(14*time.Minute)),
	}

	b := w.backtest(t, chain(watch("market", "5m", "trade"), logNode("log")), june1, june1.Add(time.Hour))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	runs := w.runs.all()
	require.Len(t, runs, 3)

	want := []struct {
		at    time.Time
		items int
	}{{june1.Add(5 * time.Minute), 2}, {june1.Add(10 * time.Minute), 1}, {june1.Add(15 * time.Minute), 1}}

	for i, x := range want {
		assert.Equal(t, x.at, runs[i].StartedAt, "run %d at its window's end", i)
		assert.Len(t, emitted(t, runs[i]), x.items, "run %d", i)
	}
}

func TestMarketActivityQuotesAndTicksFromPriceHistory(t *testing.T) {
	w := newWorld(t)

	// 0.40 to begin with; past the limits at one hour; back inside at two.
	w.market.price = func(_ domain.TokenID, t time.Time) decimal.Decimal {
		switch {
		case t.Before(june1.Add(time.Hour)):
			return d("0.40")
		case t.Before(june1.Add(2 * time.Hour)):
			return d("0.97")
		}

		return d("0.50")
	}

	b := w.backtest(t, chain(watch("market", "1m", "quote", "tick"), logNode("log")), june1, june1.Add(3*time.Hour))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	runs := w.runs.all()
	require.Len(t, runs, 2, "the price changed twice")

	// Prices are 5 minutes apart nine days back: the price stamped at one hour was known at
	// 1:05, and its window ended at 1:06.
	assert.Equal(t, june1.Add(66*time.Minute), runs[0].StartedAt)

	items := emitted(t, runs[0])
	require.Len(t, items, 2, "a quote, and a tick as it went past 0.96")

	quote, tick := items[0], items[1]
	assert.Equal(t, "quote", quote["kind"])
	assert.Equal(t, "0.97", quote["price"])
	assert.Equal(t, "5m", quote["grain"], "the event says the grain")
	assert.Equal(t, "0.95", quote["bestBid"], "the price and the assumed spread")
	assert.Equal(t, "0.99", quote["bestAsk"])
	assert.Equal(t, june1.Add(65*time.Minute), at(t, quote), "known once its bucket ended, not at its stamp")

	assert.Equal(t, "tick", tick["kind"])
	assert.Equal(t, "0.001", tick["tickSize"])
	assert.Equal(t, "5m", tick["grain"])

	later := emitted(t, runs[1])
	require.Len(t, later, 1, "only a quote: the tick does not go back")
	assert.Equal(t, "0.5", later[0]["price"])
	assert.Equal(t, june1.Add(125*time.Minute), at(t, later[0]))

	assert.True(t, flagged(b.Summary, domain.FlagAssumedBook, "market"), "its best bid and ask were assumed")
	assert.True(t, flagged(b.Summary, domain.FlagNote, "market"), "and the tick worked out")
}

func TestMarketActivityBooksFromRecordedQuotesOrPriceHistory(t *testing.T) {
	w := newWorld(t)

	w.market.price = func(_ domain.TokenID, t time.Time) decimal.Decimal {
		if t.Before(june1.Add(3 * time.Hour)) {
			return d("0.40")
		}

		return d("0.60")
	}

	require.NoError(t, w.quotes.SaveQuotes(context.Background(), []domain.Quote{{
		TokenID: "yes", At: june1.Add(30 * time.Minute),
		Bid: domain.Level{Price: d("0.39"), Size: d("120")}, Ask: domain.Level{Price: d("0.41"), Size: d("80")},
	}}))

	b := w.backtest(t, chain(watch("market", "1m", "book"), logNode("log")), june1, june1.Add(4*time.Hour))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	runs := w.runs.all()
	require.Len(t, runs, 3)

	recorded := emitted(t, runs[0])
	require.Len(t, recorded, 1)
	assert.Equal(t, june1.Add(31*time.Minute), runs[0].StartedAt)
	assert.Equal(t, "book", recorded[0]["kind"])
	assert.Equal(t, "0.39", recorded[0]["bestBid"], "the recorded quote")
	assert.Equal(t, "0.41", recorded[0]["bestAsk"])
	assert.Nil(t, recorded[0]["grain"])

	// Recorded quotes count 65 minutes: after, the book is made of the price again.
	assumed := emitted(t, runs[1])
	require.Len(t, assumed, 1)
	assert.Equal(t, june1.Add(101*time.Minute), runs[1].StartedAt)
	assert.Equal(t, "0.38", assumed[0]["bestBid"])
	assert.Equal(t, "0.42", assumed[0]["bestAsk"])
	assert.Equal(t, "5m", assumed[0]["grain"])

	moved := emitted(t, runs[2])
	require.Len(t, moved, 1)
	assert.Equal(t, "0.58", moved[0]["bestBid"])
	assert.Equal(t, june1.Add(3*time.Hour+5*time.Minute), at(t, moved[0]))

	assert.True(t, flagged(b.Summary, domain.FlagAssumedBook, "market"))
}

func TestMarketActivityResolutionAtTheClose(t *testing.T) {
	w := newWorld(t)
	w.market.closes = june1.Add(6 * time.Hour)

	b := w.backtest(t, chain(watch("market", "1m", "resolution"), logNode("log")), june1, june1.Add(day))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	runs := w.runs.all()
	require.Len(t, runs, 1)
	assert.Equal(t, june1.Add(6*time.Hour+time.Minute), runs[0].StartedAt)

	items := emitted(t, runs[0])
	require.Len(t, items, 1)
	assert.Equal(t, "resolution", items[0]["kind"])
	assert.Equal(t, "yes", items[0]["winningTokenId"])
	assert.Equal(t, "Yes", items[0]["winningOutcome"])
	assert.Equal(t, june1.Add(6*time.Hour), at(t, items[0]))
}

func TestMarketActivityTradesNeedTheArchive(t *testing.T) {
	t.Run("off: the backtest stops and says so", func(t *testing.T) {
		w := newWorld(t)
		w.market.archiveOff = true

		b := w.backtest(t, chain(watch("market", "1m", "trade"), logNode("log")), june1, june1.Add(time.Hour))
		require.Equal(t, domain.BacktestFailed, b.Status)
		assert.Contains(t, b.Error, "trade archive is off")
		assert.Empty(t, w.runs.all())
	})

	t.Run("none here: it does not start", func(t *testing.T) {
		w := newWorld(t)
		w.svc.deps.Archive = nil
		w.workflow = new(chain(watch("market", "1m", "trade"), logNode("log")))

		_, err := w.svc.Start(context.Background(), user(), "wf", Ask{From: june1, To: june1.Add(time.Hour)})
		require.ErrorIs(t, err, domain.ErrNotBacktestable)
		assert.Contains(t, err.Error(), "trade archive")
	})

	t.Run("its other events need no archive", func(t *testing.T) {
		w := newWorld(t)
		w.svc.deps.Archive = nil
		w.market.closes = june1.Add(30 * time.Minute)

		b := w.backtest(t, chain(watch("market", "1m", "resolution"), logNode("log")), june1, june1.Add(time.Hour))
		require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)
		assert.Len(t, w.runs.all(), 1)
	})
}

func TestTriggersMergeInSimulatedTime(t *testing.T) {
	w := newWorld(t)
	w.market.price = func(domain.TokenID, time.Time) decimal.Decimal { return d("0.45") }

	// A buy at 0:45 the market reports; the whale at 1:00; a seller through the resting bid
	// at 1:30, which fills it and the market reports too.
	w.market.trades = []domain.Trade{
		trade("m1", "yes", domain.SideBuy, "0.44", "10", june1.Add(45*time.Minute)),
		trade("m1", "yes", domain.SideSell, "0.38", "50", june1.Add(90*time.Minute)),
	}
	w.traders.fills = []domain.Trade{fill(whale, "0xw", "yes", domain.SideBuy, "0.44", "50", june1.Add(time.Hour))}

	rest := domain.NodeSpec{ID: "rest", Type: trading.PlaceOrderType, Params: map[string]any{
		"from": trading.FromSettings, "tokenId": "yes", "side": "buy", "price": "0.40", "shares": "20", "type": "GTC",
	}}
	filled := domain.NodeSpec{ID: "filled", Type: triggers.OrderActivityType, Params: map[string]any{"events": []any{"filled"}}}

	wf := chain(daily(), rest)
	for _, n := range []domain.NodeSpec{filled, follow(nil), watch("market", "1m", "trade")} {
		wf.Nodes = append(wf.Nodes, n)
		wf.Nodes = append(wf.Nodes, logNode("log-"+n.ID))
		wf.Connections = append(wf.Connections, domain.Connection{
			From: n.ID, FromPort: engine.DefaultPort, To: "log-" + n.ID, ToPort: engine.DefaultPort,
		})
	}

	b := w.backtest(t, wf, june1, june1.Add(3*time.Hour))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	type run struct {
		by domain.NodeID
		at time.Time
	}

	var got []run
	for _, e := range w.runs.all() {
		got = append(got, run{e.TriggeredBy, e.StartedAt})
	}

	assert.Equal(t, []run{
		{"every", june1},
		{"market", june1.Add(46 * time.Minute)},
		{"whale", june1.Add(time.Hour + 2*time.Second)},
		{"filled", june1.Add(90 * time.Minute)},
		{"market", june1.Add(91 * time.Minute)},
	}, got)
}

func TestNoEventIsSeenBeforeItHappened(t *testing.T) {
	w := newWorld(t)

	w.market.price = func(_ domain.TokenID, t time.Time) decimal.Decimal {
		return d("0.40").Add(d("0.01").Mul(decimal.NewFromInt(int64(t.Sub(june1) / time.Hour))))
	}
	w.market.closes = june1.Add(20 * time.Hour)

	for i := range 12 {
		at := june1.Add(time.Duration(i)*time.Hour + 17*time.Second)
		w.market.trades = append(w.market.trades, trade("m1", "yes", domain.SideBuy, "0.41", "1", at))
		w.traders.fills = append(w.traders.fills, fill(whale, "0xw"+at.Format("150405"), "yes", domain.SideBuy, "0.41", "5", at))
	}

	wf := chain(watch("market", "3m", "trade", "quote", "tick", "book", "resolution"), logNode("log"))
	wf.Nodes = append(wf.Nodes, follow(nil), logNode("log2"))
	wf.Connections = append(wf.Connections, domain.Connection{From: "whale", FromPort: engine.DefaultPort, To: "log2", ToPort: engine.DefaultPort})

	b := w.backtest(t, wf, june1, june1.Add(day))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	runs := w.runs.all()
	require.NotEmpty(t, runs)

	for _, e := range runs {
		items := emitted(t, e)
		require.NotEmpty(t, items)

		for _, it := range items {
			happened := at(t, it)
			assert.False(t, happened.After(e.StartedAt), "%s's %v at %s seen at %s", e.TriggeredBy, it["kind"], happened, e.StartedAt)

			// A price is known only once its bucket ended: the hour's step shows at :05.
			if it["kind"] == "quote" {
				assert.Equal(t, 5*time.Minute, happened.Sub(happened.Truncate(time.Hour)), "quote at %s", happened)
			}
		}
	}
}

func TestTraderTradesArePagedAndShared(t *testing.T) {
	w := newWorld(t)
	w.traders.page = 2

	for i := range 5 {
		w.traders.fills = append(w.traders.fills,
			fill(whale, "0xt"+string(rune('a'+i)), "yes", domain.SideBuy, "0.40", "10", june1.Add(time.Duration(i+1)*time.Hour)))
	}

	wf := chain(follow(nil), logNode("log"))

	b := w.backtest(t, wf, june1, june1.Add(day))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)
	assert.Len(t, w.runs.all(), 5)

	first := w.traders.calls()
	assert.Equal(t, 3, first, "five fills two a page: three pages of the one day")

	for i, f := range w.traders.asked {
		assert.True(t, f.Makers, "with the trader's resting orders' fills, as live")
		assert.Equal(t, june1, f.Since)
		assert.Equal(t, june1.Add(day-time.Second), f.Until, "to the day's last second")
		assert.Equal(t, domain.UserID("u1"), w.traders.whose[i], "each request the owner's, for the client's fair queue")
	}

	// Another backtest of the same day reads nothing again.
	b = w.backtest(t, wf, june1, june1.Add(day))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)
	assert.Equal(t, first, w.traders.calls(), "the day is shared")
}

func TestWalletActivityRunCap(t *testing.T) {
	w := newWorld(t)
	w.settings.MaxRuns = 2

	for i := range 5 {
		at := june1.Add(time.Duration(i+1) * time.Hour)
		w.traders.fills = append(w.traders.fills, fill(whale, "0xc"+at.Format("15"), "yes", domain.SideBuy, "0.40", "10", at))
	}

	b := w.backtest(t, chain(follow(nil), logNode("log")), june1, june1.Add(day))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	assert.Equal(t, 2, b.Summary.Runs)
	assert.Contains(t, b.Summary.Stopped, "the most runs a backtest may have, 2")
	assert.Equal(t, june1.Add(2*time.Hour+2*time.Second), b.Progress.At, "it stopped where it reached the cap")
}

func TestADayTooRecentToShareIsReadOncePerBacktest(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)

	// The day before now ended less than the Data API's settling time ago: it is not shared.
	june9 := now.Add(-day)
	w.traders.fills = []domain.Trade{
		fill(whale, "0xa", "yes", domain.SideBuy, "0.40", "10", june9.Add(time.Hour)),
		fill(whale, "0xb", "yes", domain.SideBuy, "0.40", "10", june9.Add(3*time.Hour)),
	}

	s := w.simAt(t, june9)
	p := &past{s: s}

	for _, h := range []time.Duration{2, 4, 6} {
		s.clock.set(june9.Add(h * time.Hour))

		_, err := p.Positions(ctx, ports.PositionFilter{Wallet: whale})
		require.NoError(t, err)
	}

	assert.Equal(t, 1, readsOf(w.traders, june9), "the day was read once in the backtest")

	_, err := w.svc.deps.Traders.Day(ctx, whale, june9)
	require.NoError(t, err)
	assert.Equal(t, 2, readsOf(w.traders, june9), "and is read again for another: it was not kept")
}

// readsOf counts the reads of a day's fills.
func readsOf(a *traderAPI, day time.Time) int {
	a.mu.Lock()
	defer a.mu.Unlock()

	n := 0

	for _, f := range a.asked {
		if f.Since.Equal(day) {
			n++
		}
	}

	return n
}
