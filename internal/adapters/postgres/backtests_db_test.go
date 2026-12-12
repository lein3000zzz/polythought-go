//go:build db

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

func TestBacktests(t *testing.T) {
	ctx := context.Background()

	db := fresh(t)
	repo := postgres.NewBacktests(db)
	execs := postgres.NewExecutions(db)
	alice := seedUser(t, db, "alice@example.com", domain.RoleUser)

	w := newWorkflow(alice.ID, "spreads")
	require.NoError(t, postgres.NewWorkflows(db).Create(ctx, w))

	from := at.Add(-10 * 24 * time.Hour)
	b := domain.Backtest{
		ID: domain.BacktestID(newID()), WorkflowID: w.ID, OwnerID: alice.ID, Workflow: w, From: from, To: from.Add(7 * 24 * time.Hour),
		Cash: decimal.RequireFromString("1000"), Status: domain.BacktestQueued, CreatedAt: at,
	}
	require.NoError(t, repo.CreateBacktest(ctx, b))

	t.Run("it keeps the workflow as it was asked for", func(t *testing.T) {
		got, err := repo.Backtest(ctx, b.ID)
		require.NoError(t, err)

		assert.Equal(t, domain.BacktestQueued, got.Status)
		assert.Equal(t, w.Nodes, got.Workflow.Nodes, "its graph, exact numbers and all")
		assert.Equal(t, w.Connections, got.Workflow.Connections)
		assert.Equal(t, w.Version, got.Workflow.Version)
		assert.Equal(t, from, got.From)
		assert.True(t, b.Cash.Equal(got.Cash))
		assert.Nil(t, got.Summary)

		_, err = repo.Backtest(ctx, domain.BacktestID(newID()))
		assert.ErrorIs(t, err, domain.ErrNotFound)
	})

	t.Run("it keeps how it goes", func(t *testing.T) {
		b.Status, b.StartedAt = domain.BacktestRunning, at.Add(time.Minute)
		b.Progress = domain.BacktestProgress{At: from.Add(time.Hour), Runs: 4}
		b.Summary = &domain.BacktestSummary{
			StartCash: b.Cash, Cash: decimal.RequireFromString("990.004"), EndEquity: decimal.RequireFromString("1003.255"),
			PnL: decimal.RequireFromString("3.255"), Runs: 4, Orders: 4, Fills: 3, Payouts: 1, Grain: 5 * time.Minute,
			Flags: []domain.BacktestFlag{{Kind: domain.FlagAssumedFill, NodeID: "buy", Text: "Filled at the price.", Count: 3}},
		}
		require.NoError(t, repo.SaveBacktest(ctx, b))

		got, err := repo.Backtest(ctx, b.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.BacktestRunning, got.Status)
		assert.Equal(t, b.Progress, got.Progress)
		require.NotNil(t, got.Summary)
		assert.True(t, b.Summary.EndEquity.Equal(got.Summary.EndEquity))
		assert.Equal(t, b.Summary.Flags, got.Summary.Flags)
		assert.Equal(t, 5*time.Minute, got.Summary.Grain)

		waiting, err := repo.BacktestsIn(ctx, domain.BacktestQueued, domain.BacktestRunning)
		require.NoError(t, err)
		require.Len(t, waiting, 1)

		page, err := repo.Backtests(ctx, w.ID, ports.PageFilter{})
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
	})

	t.Run("its equity, and its runs apart from the workflow's", func(t *testing.T) {
		require.NoError(t, repo.AddEquity(ctx, b.ID, []domain.EquityPoint{
			{At: from, Cash: b.Cash, Equity: b.Cash}, {At: from.Add(time.Hour), Cash: decimal.RequireFromString("990"), Equity: decimal.RequireFromString("999.5")},
		}))
		require.NoError(t, repo.AddEquity(ctx, b.ID, []domain.EquityPoint{
			{At: from.Add(time.Hour), Cash: decimal.RequireFromString("990"), Equity: decimal.RequireFromString("999.7")},
		}), "a point kept again is its hour's later one")

		points, err := repo.Equity(ctx, b.ID)
		require.NoError(t, err)
		require.Len(t, points, 2)
		assert.Equal(t, "999.7", points[1].Equity.String())

		// One of its runs, at its simulated time, long ago, and a real run and a test run.
		run := domain.NewExecution(domain.ExecutionID(newID()), w.ID, "manual", from)
		run.Test = &domain.TestRun{Backtest: b.ID}
		require.NoError(t, run.Finish(domain.ExecutionSucceeded, from.Add(time.Minute), nil))
		require.NoError(t, execs.Save(ctx, run))

		real := domain.NewExecution(domain.ExecutionID(newID()), w.ID, "manual", at)
		require.NoError(t, real.Finish(domain.ExecutionSucceeded, at, nil))
		require.NoError(t, execs.Save(ctx, real))

		test := domain.NewExecution(domain.ExecutionID(newID()), w.ID, "manual", at)
		test.Test = &domain.TestRun{}
		require.NoError(t, test.Finish(domain.ExecutionSucceeded, at, nil))
		require.NoError(t, execs.Save(ctx, test))

		runs, err := execs.BacktestRuns(ctx, w.ID, b.ID, ports.RunFilter{})
		require.NoError(t, err)
		require.Len(t, runs.Items, 1)
		assert.Equal(t, run.ID, runs.Items[0].ID)
		assert.Equal(t, b.ID, runs.Items[0].Test.Backtest)

		listed, err := execs.List(ctx, w.ID, ports.PageFilter{})
		require.NoError(t, err)
		assert.Len(t, listed.Items, 1, "the workflow's executions leave it out")

		tests, err := execs.ListTests(ctx, w.ID, ports.PageFilter{})
		require.NoError(t, err)
		require.Len(t, tests.Items, 1, "and so do its test runs")
		assert.Equal(t, test.ID, tests.Items[0].ID)

		// Its times are long ago: pruning executions and test runs leaves it to its backtest.
		n, err := execs.DeleteTestsBefore(ctx, at)
		require.NoError(t, err)
		assert.Zero(t, n)

		n, err = execs.DeleteFinishedBefore(ctx, at)
		require.NoError(t, err)
		assert.Zero(t, n)

		got, err := execs.Get(ctx, w.ID, run.ID)
		require.NoError(t, err, "it is still there")
		assert.Equal(t, b.ID, got.Test.Backtest)
	})

	t.Run("its runs by outcome and simulated time, and what they would have sent", func(t *testing.T) {
		skipped := domain.NewExecution(domain.ExecutionID(newID()), w.ID, "every", from.Add(24*time.Hour))
		skipped.Test = &domain.TestRun{Backtest: b.ID, Personal: []string{"https://example.com/secret"}, Sent: []domain.Sent{
			{NodeID: "tell", Kind: domain.SentTelegram, To: "your Telegram", Payload: []byte(`{"text": "Bought"}`), At: from.Add(24 * time.Hour)},
			{NodeID: "hook", Kind: domain.SentWebhook, To: "https://example.com/secret", Personal: true, Payload: []byte(`{}`), At: from.Add(24 * time.Hour)},
		}}
		require.NoError(t, skipped.Record(domain.NodeRun{NodeID: "post", Status: domain.NodeRunSucceeded}))
		require.NoError(t, skipped.Finish(domain.ExecutionSucceeded, from.Add(24*time.Hour+time.Minute), nil))
		require.NoError(t, execs.Save(ctx, skipped))

		failed := domain.NewExecution(domain.ExecutionID(newID()), w.ID, "every", from.Add(48*time.Hour))
		failed.Test = &domain.TestRun{Backtest: b.ID, Sent: []domain.Sent{{NodeID: "tell", Kind: domain.SentTelegram, Payload: []byte(`{}`)}}}
		require.NoError(t, failed.Record(domain.NodeRun{NodeID: "post", Status: domain.NodeRunSkipped}))
		require.NoError(t, failed.Finish(domain.ExecutionFailed, from.Add(48*time.Hour), nil))
		require.NoError(t, execs.Save(ctx, failed))

		ids := func(f ports.RunFilter) []domain.ExecutionID {
			t.Helper()

			page, err := execs.BacktestRuns(ctx, w.ID, b.ID, f)
			require.NoError(t, err)

			var out []domain.ExecutionID
			for _, e := range page.Items {
				out = append(out, e.ID)
			}

			return out
		}

		assert.Len(t, ids(ports.RunFilter{}), 3)
		assert.Equal(t, []domain.ExecutionID{failed.ID}, ids(ports.RunFilter{Status: domain.ExecutionFailed}))
		assert.Equal(t, []domain.ExecutionID{skipped.ID}, ids(ports.RunFilter{Skipped: []domain.NodeID{"other", "post"}}),
			"a node no item reached was not skipped as set")
		assert.Equal(t, []domain.ExecutionID{skipped.ID}, ids(ports.RunFilter{From: from.Add(time.Hour), To: from.Add(48 * time.Hour)}),
			"from included, to not")

		page, err := execs.BacktestSent(ctx, w.ID, b.ID, ports.SentFilter{PageFilter: ports.PageFilter{Limit: 2}})
		require.NoError(t, err)
		require.Len(t, page.Items, 2)
		assert.Equal(t, skipped.ID, page.Items[0].Run, "the oldest run first")
		assert.Equal(t, domain.NodeID("tell"), page.Items[0].Sent.NodeID)
		assert.JSONEq(t, `{"text": "Bought"}`, string(page.Items[0].Sent.Payload))
		assert.Equal(t, domain.NodeID("hook"), page.Items[1].Sent.NodeID, "a run's in the order it sent them")
		assert.True(t, page.Items[1].Sent.Personal)
		assert.Equal(t, []string{"https://example.com/secret"}, page.Items[1].Personal, "with the values to hide")
		require.NotEmpty(t, page.NextCursor)

		page, err = execs.BacktestSent(ctx, w.ID, b.ID, ports.SentFilter{PageFilter: ports.PageFilter{Limit: 2, Cursor: page.NextCursor}})
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		assert.Equal(t, failed.ID, page.Items[0].Run)
		assert.Empty(t, page.NextCursor)

		page, err = execs.BacktestSent(ctx, w.ID, b.ID, ports.SentFilter{Kind: domain.SentTelegram, NodeID: "tell"})
		require.NoError(t, err)
		assert.Len(t, page.Items, 2)

		_, err = execs.BacktestSent(ctx, w.ID, b.ID, ports.SentFilter{PageFilter: ports.PageFilter{Cursor: "nonsense"}})
		assert.ErrorIs(t, err, domain.ErrInvalidInput)
	})

	t.Run("its report and orders, and every one of the owner's", func(t *testing.T) {
		none, err := repo.Report(ctx, b.ID)
		require.NoError(t, err)
		assert.Nil(t, none, "none before it ended")

		rep := domain.BacktestReport{
			PnL:      domain.BacktestPnL{Total: decimal.RequireFromString("12.5"), Realized: decimal.RequireFromString("10")},
			Drawdown: domain.Drawdown{Dollars: decimal.RequireFromString("3"), Start: from, Bottom: from.Add(time.Hour)},
			Trades: []domain.BacktestTrade{{
				MarketID: "m1", TokenID: "yes", Question: "Will it rain?", Opened: from, Closed: from.Add(time.Hour),
				ClosedBy: domain.ClosedByPayout, PnL: decimal.RequireFromString("10"),
			}},
			TradeStats: domain.TradeStats{Closed: 1, Wins: 1, WinRate: decimal.RequireFromString("100")},
			Runs:       domain.RunTally{Total: 3, Succeeded: 2, Failed: 1},
			Sent:       []domain.SentTally{{NodeID: "tell", Kind: domain.SentTelegram, Count: 2}},
			OrdersKept: 1,
		}
		orders := []domain.PlacedOrder{{
			OrderRequest: domain.OrderRequest{TokenID: "yes", Side: domain.SideBuy, Price: decimal.RequireFromString("0.4")},
			ID:           "o1", Status: domain.OrderFilled,
		}}
		require.NoError(t, repo.SaveReport(ctx, b.ID, rep, orders))

		got, err := repo.Report(ctx, b.ID)
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.True(t, rep.PnL.Total.Equal(got.PnL.Total))
		assert.Equal(t, rep.Trades[0].Closed, got.Trades[0].Closed)
		assert.Equal(t, rep.Runs, got.Runs)
		assert.Equal(t, rep.Sent, got.Sent)

		kept, err := repo.ReportOrders(ctx, b.ID)
		require.NoError(t, err)
		require.Len(t, kept, 1)
		assert.Equal(t, domain.OrderID("o1"), kept[0].ID)

		_, err = repo.Report(ctx, domain.BacktestID(newID()))
		assert.ErrorIs(t, err, domain.ErrNotFound)

		// A second workflow's, and someone else's.
		w2 := newWorkflow(alice.ID, "momentum")
		require.NoError(t, postgres.NewWorkflows(db).Create(ctx, w2))

		b2 := b
		b2.ID, b2.WorkflowID, b2.Workflow, b2.Summary = domain.BacktestID(newID()), w2.ID, w2, nil
		require.NoError(t, repo.CreateBacktest(ctx, b2))

		bob := seedUser(t, db, "bob@example.com", domain.RoleUser)
		w3 := newWorkflow(bob.ID, "bob's")
		require.NoError(t, postgres.NewWorkflows(db).Create(ctx, w3))

		b3 := b2
		b3.ID, b3.WorkflowID, b3.OwnerID, b3.Workflow = domain.BacktestID(newID()), w3.ID, bob.ID, w3
		require.NoError(t, repo.CreateBacktest(ctx, b3))

		page, err := repo.OwnerBacktests(ctx, alice.ID, ports.PageFilter{Limit: 1})
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		assert.Equal(t, b2.ID, page.Items[0].ID, "the newest first")
		assert.Equal(t, "momentum", page.Items[0].Workflow.Name)

		page, err = repo.OwnerBacktests(ctx, alice.ID, ports.PageFilter{Cursor: page.NextCursor})
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		assert.Equal(t, b.ID, page.Items[0].ID)

		page, err = repo.OwnerBacktests(ctx, bob.ID, ports.PageFilter{})
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		assert.Equal(t, b3.ID, page.Items[0].ID)
	})

	t.Run("it goes, with its runs and equity, once kept long enough", func(t *testing.T) {
		b.Status, b.FinishedAt = domain.BacktestSucceeded, at.Add(time.Hour)
		require.NoError(t, repo.SaveBacktest(ctx, b))

		n, err := repo.DeleteBacktestsBefore(ctx, at)
		require.NoError(t, err)
		assert.Zero(t, n, "not yet")

		n, err = repo.DeleteBacktestsBefore(ctx, at.Add(2*time.Hour))
		require.NoError(t, err)
		assert.Equal(t, int64(1), n)

		runs, err := execs.BacktestRuns(ctx, w.ID, b.ID, ports.RunFilter{})
		require.NoError(t, err)
		assert.Empty(t, runs.Items, "its runs went with it")

		points, err := repo.Equity(ctx, b.ID)
		require.NoError(t, err)
		assert.Empty(t, points)

		_, err = repo.Report(ctx, b.ID)
		assert.ErrorIs(t, err, domain.ErrNotFound, "its report went with it")
	})
}

func TestDatasetsAsTheyWere(t *testing.T) {
	ctx := context.Background()

	db := fresh(t)
	store := postgres.NewDatasets(db)
	alice := seedUser(t, db, "alice@example.com", domain.RoleUser)

	d := domain.Dataset{ID: "0193a1b2-0000-7000-8000-000000000011", OwnerID: alice.ID, Name: "signals", KeyField: "k", CreatedAt: at, UpdatedAt: at}
	require.NoError(t, store.Create(ctx, d))

	require.NoError(t, store.Append(ctx, d.ID, []ports.NewRow{
		{Key: "a", At: at, Row: []byte(`{"k":"a","v":1}`)},
		{Key: "a", At: at.Add(2 * time.Hour), Row: []byte(`{"k":"a","v":2}`)},
	}, 0, at.Add(2*time.Hour)))

	row, err := store.LatestBefore(ctx, d.ID, "a", at.Add(time.Hour))
	require.NoError(t, err)
	assert.JSONEq(t, `{"k":"a","v":1}`, string(row.Row))

	_, err = store.LatestBefore(ctx, d.ID, "a", at)
	assert.ErrorIs(t, err, domain.ErrNotFound, "a row recorded at the time was not there before it")

	rows, err := store.NewestBefore(ctx, d.ID, 10, at.Add(time.Hour))
	require.NoError(t, err)
	assert.Len(t, rows, 1)

	got, err := store.Get(ctx, alice.ID, "signals")
	require.NoError(t, err)
	assert.True(t, got.ReplacedAt.IsZero(), "never replaced")

	stage, err := store.Stage(ctx, d.ID, at.Add(3*time.Hour))
	require.NoError(t, err)
	require.NoError(t, store.StageRows(ctx, d.ID, stage, []ports.NewRow{{Key: "a", At: at.Add(3 * time.Hour), Row: []byte(`{"k":"a","v":3}`)}}))
	require.NoError(t, store.Swap(ctx, d.ID, stage, at.Add(3*time.Hour)))

	got, err = store.Get(ctx, alice.ID, "signals")
	require.NoError(t, err)
	assert.Equal(t, at.Add(3*time.Hour), got.ReplacedAt, "replaced whole then")
}
