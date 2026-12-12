package backtests

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/httpreq"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/output"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/telegram"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
)

func TestReportOfAWeekThatPaidOut(t *testing.T) {
	w := newWorld(t)
	w.market.closes = time.Date(2026, 6, 5, 12, 0, 0, 0, time.UTC)

	for day := range 7 {
		at := june1.Add(time.Duration(day) * 24 * time.Hour)
		w.market.trades = append(w.market.trades,
			trade("m1", "yes", domain.SideBuy, "0.43", "100", at.Add(2*time.Minute)),
			trade("m2", "up", domain.SideBuy, "0.31", "100", at.Add(3*time.Minute)),
		)
	}

	b := w.backtest(t, chain(daily(), buyOf("buyUp", "up", "0.50", "10"), buyOf("buy", "yes", "0.50", "10")), june1, june1.Add(7*day))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	got, err := w.svc.Report(context.Background(), user(), "wf", b.ID)
	require.NoError(t, err)
	require.NotNil(t, got.Report)

	r := got.Report
	require.Len(t, r.Trades, 2, "Yes, bought five days and paid out; Up, bought seven and still held")

	yes, up := r.Trades[0], r.Trades[1]
	if yes.TokenID != "yes" {
		yes, up = up, yes
	}

	assert.Equal(t, domain.ClosedByPayout, yes.ClosedBy)
	assert.Equal(t, w.market.closes, yes.Closed)
	assert.Equal(t, "Will it rain?", yes.Question, "named as Polymarket has it")
	assert.Equal(t, "Yes", yes.Outcome)
	assert.True(t, yes.PnL.IsPositive(), "bought at 0.43, paid $1: %s", yes.PnL)
	assert.True(t, up.Open())
	assert.True(t, up.Held.IsPositive())

	assert.Equal(t, 1, r.TradeStats.Closed)
	assert.Equal(t, 1, r.TradeStats.Wins)
	assert.True(t, d("100").Equal(r.TradeStats.WinRate))
	assert.Equal(t, 1, r.TradeStats.Open)

	s := b.Summary
	assert.True(t, r.PnL.Total.Equal(s.PnL))
	assert.True(t, r.PnL.Realized.Equal(yes.PnL))
	assert.True(t, r.PnL.Realized.Add(r.PnL.Unrealized).Sub(s.PnL).Abs().LessThan(d("0.000001")),
		"realized %s and unrealized %s make the P&L %s", r.PnL.Realized, r.PnL.Unrealized, s.PnL)

	require.Len(t, r.Markets, 2)
	assert.Equal(t, domain.MarketID("m1"), r.Markets[0].MarketID, "the larger gain first")

	assert.Equal(t, 15, r.OrdersKept, "its 14 orders and the payout")
	assert.NotEmpty(t, got.Equity)

	// The payout's moment is on the curve.
	assert.Contains(t, got.Equity, func() domain.EquityPoint {
		for _, p := range got.Equity {
			if p.At.Equal(w.market.closes) {
				return p
			}
		}

		return domain.EquityPoint{}
	}(), "a point at the close")

	t.Run("its tables", func(t *testing.T) {
		trades, err := w.svc.Export(context.Background(), user(), "wf", b.ID, TableTrades)
		require.NoError(t, err)
		assert.Len(t, trades.Rows, 2)

		orders, err := w.svc.Export(context.Background(), user(), "wf", b.ID, TableOrders)
		require.NoError(t, err)
		assert.Len(t, orders.Rows, 15)

		equity, err := w.svc.Export(context.Background(), user(), "wf", b.ID, TableEquity)
		require.NoError(t, err)
		assert.Len(t, equity.Rows, len(got.Equity))

		_, err = w.svc.Export(context.Background(), user(), "wf", b.ID, "flags")
		assert.ErrorIs(t, err, domain.ErrInvalidInput)

		_, err = w.svc.Export(context.Background(), auth.Principal{User: domain.User{ID: "u2"}}, "wf", b.ID, TableTrades)
		assert.ErrorIs(t, err, domain.ErrNotFound, "someone else's")
	})

	t.Run("as a dataset", func(t *testing.T) {
		d, err := w.svc.SaveAsDataset(context.Background(), user(), "wf", b.ID, TableTrades, "week-trades")
		require.NoError(t, err)
		assert.Equal(t, 2, d.Rows)

		var row map[string]any
		require.NoError(t, json.Unmarshal(w.made.made["week-trades"][0], &row))
		assert.Contains(t, row, "pnl")

		_, err = w.svc.SaveAsDataset(context.Background(), user(), "wf", b.ID, TableTrades, "week-trades")
		assert.ErrorIs(t, err, domain.ErrDatasetExists, "the datasets service's own rules")

		_, err = w.svc.SaveAsDataset(context.Background(), user(), "wf", b.ID, TableOrders, "week-orders")
		assert.ErrorIs(t, err, domain.ErrInvalidInput, "trades or the equity curve")

		// Past what a dataset may have: refused before it is made.
		w.made.limits.Rows = 5
		_, err = w.svc.SaveAsDataset(context.Background(), user(), "wf", b.ID, TableEquity, "week-equity")
		assert.ErrorIs(t, err, domain.ErrDatasetFull)
		assert.NotContains(t, w.made.made, "week-equity")

		// Past the owner's storage, found on the way: what was made goes.
		w.made.limits.Rows, w.made.failAt = 100_000, 1
		_, err = w.svc.SaveAsDataset(context.Background(), user(), "wf", b.ID, TableEquity, "week-equity")
		assert.ErrorIs(t, err, domain.ErrDatasetFull)
		assert.Contains(t, w.made.deleted, "week-equity")

		w.made.off = true
		_, err = w.svc.SaveAsDataset(context.Background(), user(), "wf", b.ID, TableEquity, "week-equity")
		assert.ErrorIs(t, err, domain.ErrDataOff, "where an admin keeps the user from datasets")
	})
}

func TestBacktestRunsByOutcomeAndDate(t *testing.T) {
	w := newWorld(t)

	post := domain.NodeSpec{ID: "post", Type: httpreq.RequestType, Params: map[string]any{
		"method": "POST", "url": "https://example.com/write", engine.InBacktests: engine.BacktestSkip,
	}}

	b := w.backtest(t, chain(daily(), post, domain.NodeSpec{ID: "log", Type: "output.log"}), june1, june1.Add(3*day))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	runs := func(q RunQuery) []domain.Execution {
		t.Helper()

		page, err := w.svc.Runs(context.Background(), user(), "wf", b.ID, q)
		require.NoError(t, err)

		return page.Items
	}

	assert.Len(t, runs(RunQuery{}), 3)
	assert.Len(t, runs(RunQuery{Outcome: OutcomeSucceeded}), 3)
	assert.Empty(t, runs(RunQuery{Outcome: OutcomeFailed}))
	assert.Len(t, runs(RunQuery{Outcome: OutcomeSkipped}), 3, "each skipped the POST")

	day2 := runs(RunQuery{From: june1.Add(day), To: june1.Add(2 * day)})
	require.Len(t, day2, 1, "by simulated time")
	assert.Equal(t, june1.Add(day), day2[0].StartedAt)

	_, err := w.svc.Runs(context.Background(), user(), "wf", b.ID, RunQuery{Outcome: "lost"})
	assert.ErrorIs(t, err, domain.ErrInvalidInput)

	rep, err := w.repo.Report(context.Background(), b.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.RunTally{Total: 3, Succeeded: 3, Skipped: 3, SkippedNodes: 3}, rep.Runs)

	t.Run("with no node skipped, none", func(t *testing.T) {
		w := newWorld(t)
		b := w.backtest(t, chain(daily(), domain.NodeSpec{ID: "log", Type: "output.log"}), june1, june1.Add(day))

		page, err := w.svc.Runs(context.Background(), user(), "wf", b.ID, RunQuery{Outcome: OutcomeSkipped})
		require.NoError(t, err)
		assert.Empty(t, page.Items)
	})
}

func TestBacktestSentIsListedAsTheCallerMaySeeIt(t *testing.T) {
	w := newWorld(t)

	b := w.backtest(t, chain(daily(),
		domain.NodeSpec{ID: "tell", Type: telegram.SendType, Params: map[string]any{"message": "Bought"}},
		domain.NodeSpec{ID: "hook", Type: output.WebhookType, Params: map[string]any{"url": "https://example.com/secret-hook"}},
	), june1, june1.Add(2*day))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	page, err := w.svc.Sent(context.Background(), user(), "wf", b.ID, ports.SentFilter{})
	require.NoError(t, err)
	require.Len(t, page.Items, 4, "a message and a webhook, each day")
	assert.Equal(t, domain.NodeID("tell"), page.Items[0].Sent.NodeID, "the oldest first")
	assert.NotEmpty(t, page.Items[0].Run)

	page, err = w.svc.Sent(context.Background(), user(), "wf", b.ID, ports.SentFilter{NodeID: "hook"})
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	assert.Equal(t, "https://example.com/secret-hook", page.Items[0].Sent.To)

	// Hidden as the run's own record is.
	w.hide = func(_ auth.Principal, e domain.Execution) domain.Execution {
		t := *e.Test
		t.Sent = []domain.Sent{t.Sent[0]}
		t.Sent[0].To = "(hidden)"
		e.Test = &t

		return e
	}

	page, err = w.svc.Sent(context.Background(), user(), "wf", b.ID, ports.SentFilter{Kind: domain.SentWebhook})
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	assert.Equal(t, "(hidden)", page.Items[0].Sent.To)
}

func TestCompareTwoBacktests(t *testing.T) {
	w := newWorld(t)
	wf := chain(daily(), domain.NodeSpec{ID: "log", Type: "output.log"})

	a := w.backtest(t, wf, june1, june1.Add(2*day))

	wf.Version = 4
	b := w.backtest(t, wf, june1.Add(day), june1.Add(3*day))

	c, err := w.svc.Compare(context.Background(), user(), a.ID, b.ID)
	require.NoError(t, err)
	assert.Equal(t, a.ID, c.A.Backtest.ID)
	assert.Equal(t, b.ID, c.B.Backtest.ID)
	require.NotNil(t, c.A.Report)
	assert.NotEmpty(t, c.B.Equity)

	var kinds []string
	for _, d := range c.Differences {
		kinds = append(kinds, d.Kind)
	}

	assert.Equal(t, []string{DiffVersion, DiffPeriod}, kinds)

	_, err = w.svc.Compare(context.Background(), auth.Principal{User: domain.User{ID: "u2"}}, a.ID, b.ID)
	assert.ErrorIs(t, err, domain.ErrNotFound, "only one's own")

	mine, err := w.svc.Mine(context.Background(), user(), ports.PageFilter{})
	require.NoError(t, err)
	require.Len(t, mine.Items, 2)
	assert.Equal(t, b.ID, mine.Items[0].ID, "the newest first")
}

func TestReportBeforeItEnded(t *testing.T) {
	w := newWorld(t)
	w.workflow = func() *domain.Workflow { wf := chain(daily()); return &wf }()

	b, err := w.svc.Start(context.Background(), user(), "wf", Ask{From: june1, To: june1.Add(day)})
	require.NoError(t, err)

	got, err := w.svc.Report(context.Background(), user(), "wf", b.ID)
	require.NoError(t, err)
	assert.Nil(t, got.Report, "queued: nothing to report yet")

	_, err = w.svc.Export(context.Background(), user(), "wf", b.ID, TableTrades)
	assert.ErrorIs(t, err, domain.ErrConflict)

	_, err = w.svc.SaveAsDataset(context.Background(), user(), "wf", b.ID, TableEquity, "early")
	assert.ErrorIs(t, err, domain.ErrConflict)
}
