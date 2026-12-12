package backtests

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/ai"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/data"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/httpreq"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/testruns"
)

// simAt is a backtest's simulation of the world's workflow, its clock at t.
func (w *world) simAt(t *testing.T, at time.Time) *sim {
	t.Helper()

	if w.workflow == nil {
		w.workflow = new(chain(daily(), buy("10")))
	}

	b := domain.Backtest{
		ID: "b1", WorkflowID: "wf", OwnerID: "u1", Workflow: *w.workflow, From: at, To: at.Add(day), Cash: d("1000"),
	}

	s, err := w.svc.newSim(context.Background(), b, w.settings)
	require.NoError(t, err)

	return s
}

func TestPastMarketsShowOnlyWhatWasKnown(t *testing.T) {
	ctx := context.Background()

	t.Run("a market not started yet is not there", func(t *testing.T) {
		w := newWorld(t)
		p := &past{s: w.simAt(t, time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC))}

		_, err := p.GetMarket(ctx, "m1")
		assert.ErrorIs(t, err, domain.ErrNotFound)

		page, err := p.ListMarkets(ctx, ports.MarketFilter{})
		require.NoError(t, err)
		assert.Empty(t, page.Items)

		page, err = p.ListMarkets(ctx, ports.MarketFilter{TokenIDs: []domain.TokenID{"yes"}})
		require.NoError(t, err)
		assert.Empty(t, page.Items, "nor when named")
	})

	t.Run("a market resolved since is open then, at its price then", func(t *testing.T) {
		w := newWorld(t)
		w.market.closes = time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		p := &past{s: w.simAt(t, june1)}

		m, err := p.GetMarket(ctx, "m1")
		require.NoError(t, err)
		assert.Equal(t, domain.MarketOpen, m.Status, "its result was not known yet")
		assert.True(t, m.AcceptingOrders)
		assert.True(t, m.ClosedAt.IsZero(), "nor when it would close")
		assert.True(t, d("0.40").Equal(m.Outcomes[0].Price), "Yes at its price then, not 1: %s", m.Outcomes[0].Price)
		assert.True(t, d("0.60").Equal(m.Outcomes[1].Price))

		// Open then, though closed now: in the list of open markets.
		page, err := p.ListMarkets(ctx, ports.MarketFilter{})
		require.NoError(t, err)
		assert.Empty(t, page.Items, "not among those open now")
		require.Equal(t, phaseClosed, page.NextCursor, "it goes on to those closed now")

		page, err = p.ListMarkets(ctx, ports.MarketFilter{Cursor: page.NextCursor})
		require.NoError(t, err)
		require.Len(t, page.Items, 1, "and finds it there, open then")
		assert.Equal(t, domain.MarketOpen, page.Items[0].Status)

		closed := true
		page, err = p.ListMarkets(ctx, ports.MarketFilter{Closed: &closed})
		require.NoError(t, err)
		assert.Empty(t, page.Items, "not among the closed then")
	})

	t.Run("after its actual close its result shows", func(t *testing.T) {
		w := newWorld(t)
		w.market.closes = time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)
		p := &past{s: w.simAt(t, time.Date(2026, 6, 5, 12, 0, 1, 0, time.UTC))}

		m, err := p.GetMarket(ctx, "m1")
		require.NoError(t, err)
		assert.Equal(t, domain.MarketResolved, m.Status)
		assert.True(t, d("1").Equal(m.Outcomes[0].Price))
	})

	t.Run("volume and liquidity are flagged as they are now", func(t *testing.T) {
		w := newWorld(t)
		s := w.simAt(t, june1)
		p := &past{s: s}

		_, err := p.ListMarkets(ctx, ports.MarketFilter{MinLiquidity: d("100")})
		require.NoError(t, err)

		assert.True(t, flagged(&domain.BacktestSummary{Flags: s.flags.all()}, domain.FlagLookahead, ""))
	})
}

func TestPastPriceHistoryStopsAtTheClock(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.market.closes = time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)

	at := june1.Add(3 * time.Hour)
	p := &past{s: w.simAt(t, at)}

	page, err := p.PriceHistory(ctx, ports.PriceHistoryFilter{TokenID: "yes", Since: june1, Bucket: time.Hour})
	require.NoError(t, err)

	// The point stamped 3 o'clock stands for the hour from then: not known at 3.
	require.Len(t, page.Items, 3, "from June 1 to the last hour ended by the clock, 3 o'clock")

	for i, pt := range page.Items {
		assert.False(t, pt.Settlement, "the settlement point the history ends with is dropped")
		assert.Equal(t, june1.Add(time.Duration(i)*time.Hour), pt.At, "at the time Polymarket stamped it")
	}

	asked := w.market.asked[len(w.market.asked)-1]
	assert.Equal(t, at.Add(time.Second), asked.Until, "nothing after the clock was asked for")

	// The shared prices drop it too.
	pt, ok, err := w.svc.deps.Prices.At(ctx, "yes", time.Hour, time.Date(2026, 6, 9, 0, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	require.True(t, ok)
	assert.False(t, pt.Settlement)
	assert.True(t, d("0.40").Equal(pt.Price), "the last price before it, not its result: %s", pt.Price)
}

func TestPastTradesStopAtTheClock(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.market.trades = []domain.Trade{
		{MarketID: "m1", TokenID: "yes", At: june1.Add(time.Hour), Price: d("0.4"), Size: d("10")},
		{MarketID: "m1", TokenID: "yes", At: june1.Add(3 * time.Hour), Price: d("0.5"), Size: d("10")},
	}

	p := &past{s: w.simAt(t, june1.Add(2*time.Hour))}

	page, err := p.Trades(ctx, ports.TradeFilter{MarketIDs: []domain.MarketID{"m1"}})
	require.NoError(t, err)
	require.Len(t, page.Items, 1, "the trade after the clock is not seen")
}

func TestPastDatasetsAsTheyWere(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.rows.list = []domain.DatasetRow{
		{Seq: 1, Key: "a", At: june1.Add(-time.Hour), Row: []byte(`{"v":1}`)},
		{Seq: 2, Key: "a", At: june1.Add(time.Hour), Row: []byte(`{"v":2}`)},
	}

	s := w.simAt(t, june1)
	reads := datasetsPast{s: s}
	set := domain.Dataset{ID: "ds", Name: "signals"}

	row, err := reads.Latest(ctx, set, "a")
	require.NoError(t, err)
	assert.JSONEq(t, `{"v":1}`, string(row.Row), "the row recorded after the clock is not seen")

	rows, err := reads.Newest(ctx, set, 10)
	require.NoError(t, err)
	assert.Len(t, rows, 1)

	// Replaced whole since: read as it is now, flagged.
	set.ReplacedAt = june1.Add(2 * time.Hour)

	row, err = reads.Latest(ctx, set, "a")
	require.NoError(t, err)
	assert.JSONEq(t, `{"v":2}`, string(row.Row))
	assert.True(t, flagged(&domain.BacktestSummary{Flags: s.flags.all()}, domain.FlagLookahead, ""))

	// Replaced before the clock: its rows then were as they are, those before then.
	set.ReplacedAt = june1.Add(-2 * time.Hour)
	row, err = reads.Latest(ctx, set, "a")
	require.NoError(t, err)
	assert.JSONEq(t, `{"v":1}`, string(row.Row))
}

func TestPastQuotesCountWhileFresh(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)

	at := june1.Add(10 * time.Hour)
	require.NoError(t, w.quotes.SaveQuotes(ctx, []domain.Quote{{
		TokenID: "yes", At: at.Add(-70 * time.Minute),
		Bid: domain.Level{Price: d("0.38"), Size: d("50")}, Ask: domain.Level{Price: d("0.41"), Size: d("20")},
	}}))

	s := w.simAt(t, at)
	p := &past{s: s}

	books, err := p.OrderBooks(ctx, "yes")
	require.NoError(t, err)
	require.Len(t, books, 1)
	assert.True(t, d("0.42").Equal(books[0].Asks[0].Price), "a quote 70 minutes old is a gap in recording: the price "+
		"and the spread instead, %s", books[0].Asks[0].Price)
	assert.True(t, books[0].Asks[0].Size.IsZero(), "its size unknown")

	require.NoError(t, w.quotes.SaveQuotes(ctx, []domain.Quote{{
		TokenID: "yes", At: at.Add(-30 * time.Minute),
		Bid: domain.Level{Price: d("0.38"), Size: d("50")}, Ask: domain.Level{Price: d("0.41"), Size: d("20")},
	}}))

	books, err = p.OrderBooks(ctx, "yes")
	require.NoError(t, err)
	assert.True(t, d("0.41").Equal(books[0].Asks[0].Price), "one 30 minutes old counts")
	assert.True(t, d("20").Equal(books[0].Asks[0].Size))

	// A buy takes no more than the shares recorded there.
	m := &market{s: s}
	o := domain.PlacedOrder{OrderRequest: domain.OrderRequest{TokenID: "yes", Side: domain.SideBuy, Type: domain.OrderFAK,
		Price: d("0.45"), Shares: d("30")}, CreatedAt: at}

	fills, status, _, err := m.Take(ctx, o, domain.FeeSchedule{})
	require.NoError(t, err)
	assert.Equal(t, domain.OrderPartial, status)
	require.Len(t, fills, 1)
	assert.True(t, d("20").Equal(fills[0].Shares))
	assert.True(t, d("0.41").Equal(fills[0].Price))
	assert.True(t, flagged(&domain.BacktestSummary{Flags: s.flags.all()}, domain.FlagRecordedFill, ""))

	// A FOK it cannot fill wholly fills nothing.
	o.Type = domain.OrderFOK
	fills, status, _, err = m.Take(ctx, o, domain.FeeSchedule{})
	require.NoError(t, err)
	assert.Equal(t, domain.OrderUnfilled, status)
	assert.Empty(t, fills)
}

func TestAssumedFillsKeepToTheLimit(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	s := w.simAt(t, june1)
	m := &market{s: s}

	sell := domain.PlacedOrder{OrderRequest: domain.OrderRequest{TokenID: "yes", Side: domain.SideSell, Type: domain.OrderFAK,
		Price: d("0.39"), Shares: d("10")}, CreatedAt: june1}

	_, status, reason, err := m.Take(ctx, sell, domain.FeeSchedule{})
	require.NoError(t, err)
	assert.Equal(t, domain.OrderUnfilled, status, "0.40 less the 2¢ spread is under its limit")
	assert.Contains(t, reason, "0.38")

	sell.Price = d("0.38")
	fills, status, _, err := m.Take(ctx, sell, domain.FeeSchedule{Rate: d("0.02")})
	require.NoError(t, err)
	assert.Equal(t, domain.OrderFilled, status)
	assert.True(t, d("0.38").Equal(fills[0].Price))
	assert.True(t, fills[0].Fee.IsPositive(), "the taker fee is paid")
}

func TestSpreadAroundKeepsToTheTicks(t *testing.T) {
	bid, ask := spreadAround(d("0.405"), d("0.02"), d("0.01"))
	assert.True(t, d("0.38").Equal(bid), bid.String())
	assert.True(t, d("0.43").Equal(ask), ask.String())

	bid, ask = spreadAround(d("0.99"), d("0.02"), d("0.01"))
	assert.True(t, d("0.97").Equal(bid))
	assert.True(t, ask.IsZero(), "no ask past 0.99")

	bid, _ = spreadAround(d("0.01"), d("0.02"), d("0.01"))
	assert.True(t, bid.IsZero(), "no bid under a tick")
}

func TestPastPortfolioIsHeldAndFlagged(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	s := w.simAt(t, june1)
	p := &past{s: s}

	v, err := p.PortfolioValue(ctx, "0xtrader")
	require.NoError(t, err)
	assert.True(t, d("12345").Equal(v))

	w.market.worth = d("1")
	v, err = p.PortfolioValue(ctx, "0xtrader")
	require.NoError(t, err)
	assert.True(t, d("12345").Equal(v), "held for the whole backtest")
	assert.True(t, flagged(&domain.BacktestSummary{Flags: s.flags.all()}, domain.FlagCopySizing, ""))
}

func TestPlanRefusesWhatItCannotReplay(t *testing.T) {
	w := newWorld(t)

	plan := func(nodes ...domain.NodeSpec) error {
		_, err := planFor(w.registry, chain(nodes...), june1, time.Second)
		return err
	}

	for name, tc := range map[string]struct {
		nodes []domain.NodeSpec
		says  string
	}{
		"a node set to refuse, by default": {
			[]domain.NodeSpec{daily(), {ID: "get", Name: "Fetch", Type: httpreq.RequestType, Params: map[string]any{"url": "https://x"}}},
			`"Fetch" cannot see the past as it was`,
		},
		"an inbound webhook": {
			[]domain.NodeSpec{{ID: "h", Type: triggers.WebhookType}},
			"cannot be backtested",
		},
		"a manual trigger alone": {
			[]domain.NodeSpec{{ID: "go", Type: triggers.ManualType}},
			"Manual triggers cannot be backtested",
		},
		"a Local agent set to run live": {
			[]domain.NodeSpec{daily(), {ID: "agent", Type: ai.LocalAgentType, Params: map[string]any{engine.InBacktests: engine.BacktestLive}}},
			"cannot run live",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, ok := w.registry.Type(tc.nodes[len(tc.nodes)-1].Type); !ok {
				t.Skip("not registered in this world")
			}

			err := plan(tc.nodes...)
			require.ErrorIs(t, err, domain.ErrNotBacktestable)
			assert.Contains(t, err.Error(), tc.says)
		})
	}

	t.Run("a Manual trigger beside a schedule is noted, and never fires", func(t *testing.T) {
		p, err := planFor(w.registry, domain.Workflow{Nodes: []domain.NodeSpec{daily(), {ID: "go", Type: triggers.ManualType}}},
			june1, time.Second)
		require.NoError(t, err)
		assert.Len(t, p.triggers, 1)
		assert.True(t, flagged(&domain.BacktestSummary{Flags: p.flags}, domain.FlagNote, "go"))
	})

	t.Run("Market activity with no tokens is refused for its settings", func(t *testing.T) {
		_, err := planFor(w.registry, chain(domain.NodeSpec{ID: "m", Type: triggers.MarketType}), june1, time.Second)
		require.ErrorIs(t, err, domain.ErrInvalidInput)
		assert.Contains(t, err.Error(), "tokens")
	})

	t.Run("Wallet activity with every trader off is noted, and never fires", func(t *testing.T) {
		p, err := planFor(w.registry, chain(domain.NodeSpec{ID: "w", Type: triggers.WalletActivityType, Params: map[string]any{
			"traders": []any{map[string]any{"label": "Off", "address": "0x1111111111111111111111111111111111111111", "on": false}},
		}}), june1, time.Second)
		require.NoError(t, err)
		require.Len(t, p.triggers, 1)
		assert.True(t, flagged(&domain.BacktestSummary{Flags: p.flags}, domain.FlagNote, "w"))
	})

	t.Run("Ask a model set to skip", func(t *testing.T) {
		if _, _, ok := w.registry.Type(data.AskType); !ok {
			t.Skip("Ask a model is not registered in this world")
		}

		p, err := planFor(w.registry, chain(daily(), domain.NodeSpec{ID: "ask", Type: data.AskType,
			Params: map[string]any{engine.InBacktests: engine.BacktestSkip}}), june1, time.Second)
		require.NoError(t, err)
		assert.Equal(t, []domain.NodeID{"ask"}, p.skip)
	})
}

func TestBacktestOwnAccountAnswersForTheOwnersWallets(t *testing.T) {
	w := newWorld(t)
	w.market.archiveOff = true
	s := w.simAt(t, june1)
	ctx := ports.WithUser(ports.WithClock(context.Background(), s.clock), "u1")

	_, err := s.sb.Trading().Place(ctx, domain.OrderRequest{
		WorkflowID: "wf", OwnerID: "u1", TokenID: "yes", Side: domain.SideBuy, Type: domain.OrderFOK, Price: d("0.50"), Shares: d("10"),
	})
	require.NoError(t, err)

	sbctx := withSandbox(ctx, s)

	page, err := positionsOf(sbctx, "0xMINE")
	require.NoError(t, err)
	require.Len(t, page.Items, 1, "the backtest's own holding, for the owner's wallet")
	assert.True(t, d("10").Equal(page.Items[0].Size))

	page, err = positionsOf(sbctx, "0xsomeoneelse")
	require.NoError(t, err, "anyone else's are rebuilt from their trades")
	assert.Empty(t, page.Items, "and they had none")
	assert.Zero(t, w.today.read, "never read as they are now")

	_, err = testruns.Positions{}.Positions(sbctx, ports.PositionFilter{MarketIDs: []domain.MarketID{"m1"}})
	assert.ErrorIs(t, err, testruns.ErrNotInBacktest, "a market's holders are known only as they are now")

	cash, err := balanceOf(sbctx)
	require.NoError(t, err)
	assert.True(t, d("1000").Sub(d("4.2")).Equal(cash), "the backtest's cash, %s", cash)
}

func withSandbox(ctx context.Context, s *sim) context.Context {
	return ports.WithSandbox(ctx, s.sb)
}

func positionsOf(ctx context.Context, wallet domain.WalletAddress) (ports.Page[domain.Position], error) {
	return testruns.Positions{}.Positions(ctx, ports.PositionFilter{Wallet: wallet})
}

func balanceOf(ctx context.Context) (decimal.Decimal, error) {
	return testruns.Account{}.CollateralBalance(ctx, domain.PolymarketCredentials{})
}
