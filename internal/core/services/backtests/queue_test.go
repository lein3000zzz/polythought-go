package backtests

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
)

// gated runs nothing until let go: each run says it began, then waits for its turn or for
// its backtest to stop.
type gated struct {
	began chan domain.UserID
	go_   chan struct{}
}

func (g gated) Execute(ctx context.Context, w domain.Workflow, trigger domain.NodeID, _ engine.Ports, _ ...engine.ExecuteOption) (engine.Result, error) {
	g.began <- w.OwnerID

	select {
	case <-g.go_:
	case <-ctx.Done():
	}

	return engine.Result{Execution: domain.Execution{ID: domain.ExecutionID("run-" + string(w.OwnerID)), WorkflowID: w.ID,
		TriggeredBy: trigger, Status: domain.ExecutionSucceeded}}, nil
}

// anyones gives each user a workflow of their own by any ID.
type anyones struct{ w domain.Workflow }

func (a anyones) Get(_ context.Context, p auth.Principal, id domain.WorkflowID) (domain.Workflow, error) {
	w := a.w
	w.ID, w.OwnerID = id, p.User.ID

	return w, nil
}

func (a anyones) Backtestable(ctx context.Context, p auth.Principal, id domain.WorkflowID) (domain.Workflow, error) {
	return a.Get(ctx, p, id)
}

func (anyones) ForCaller(_ auth.Principal, e domain.Execution) domain.Execution { return e }

func TestBacktestQueueOnePerUserAndCancel(t *testing.T) {
	ctx := t.Context()
	w := newWorld(t)

	g := gated{began: make(chan domain.UserID, 8), go_: make(chan struct{})}
	w.svc.deps.Executor = g
	w.svc.deps.Workflows = anyones{w: chain(daily(), buy("10"))}

	alice, bob := user(), auth.Principal{User: domain.User{ID: "u2"}}
	period := Ask{From: june1, To: june1.Add(2 * day)}

	first, err := w.svc.Start(ctx, alice, "wa", period)
	require.NoError(t, err)

	second, err := w.svc.Start(ctx, alice, "wa", period)
	require.NoError(t, err)

	theirs, err := w.svc.Start(ctx, bob, "wb", period)
	require.NoError(t, err)

	w.svc.startDue(ctx)

	began := map[domain.UserID]bool{}
	for range 2 {
		select {
		case who := <-g.began:
			began[who] = true
		case <-time.After(5 * time.Second):
			t.Fatal("two backtests should have started")
		}
	}

	assert.Equal(t, map[domain.UserID]bool{"u1": true, "u2": true}, began, "one each: alice's second waits for her first")

	status := func(id domain.BacktestID) domain.BacktestStatus {
		b, err := w.repo.Backtest(ctx, id)
		require.NoError(t, err)

		return b.Status
	}

	assert.Equal(t, domain.BacktestRunning, status(first.ID))
	assert.Equal(t, domain.BacktestQueued, status(second.ID))
	assert.Equal(t, domain.BacktestRunning, status(theirs.ID))

	// Cancelled while it waits, it never starts.
	got, err := w.svc.Cancel(ctx, alice, "wa", second.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.BacktestCancelled, got.Status)

	// Nor may anyone else cancel one.
	_, err = w.svc.Cancel(ctx, bob, "wa", first.ID)
	require.ErrorIs(t, err, domain.ErrNotFound)

	// Cancelled while it runs, it stops where it is.
	_, err = w.svc.Cancel(ctx, alice, "wa", first.ID)
	require.NoError(t, err)

	require.Eventually(t, func() bool { return status(first.ID) == domain.BacktestCancelled }, 5*time.Second, 10*time.Millisecond)

	b, err := w.repo.Backtest(ctx, first.ID)
	require.NoError(t, err)
	assert.Equal(t, "Cancelled by its owner.", b.Error)
	require.NotNil(t, b.Summary, "what it came to so far is kept")
	assert.Equal(t, june1, b.Progress.At)

	// Bob's goes on to its end.
	close(g.go_)
	require.Eventually(t, func() bool { return status(theirs.ID) == domain.BacktestSucceeded }, 5*time.Second, 10*time.Millisecond)

	w.svc.Wait()
	assert.Equal(t, domain.BacktestCancelled, status(second.ID), "alice's second never ran")
}

func TestBacktestsQueuedPerUserAreCapped(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.svc.deps.Workflows = anyones{w: chain(daily(), buy("10"))}

	for range maxQueued {
		_, err := w.svc.Start(ctx, user(), "wa", Ask{From: june1, To: june1.Add(day)})
		require.NoError(t, err)
	}

	_, err := w.svc.Start(ctx, user(), "wa", Ask{From: june1, To: june1.Add(day)})
	assert.ErrorIs(t, err, domain.ErrRateLimited)
}

func TestBacktestsLeftRunningFail(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.workflow = new(chain(daily(), buy("10")))

	b, err := w.svc.Start(ctx, user(), "wf", Ask{From: june1, To: june1.Add(day)})
	require.NoError(t, err)

	b.Status = domain.BacktestRunning
	require.NoError(t, w.repo.SaveBacktest(ctx, b))

	w.svc.orphans(ctx)

	got, err := w.repo.Backtest(ctx, b.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.BacktestFailed, got.Status)
	assert.Contains(t, got.Error, "server stopped")
}

func TestBacktestsPrunedPastTheirKeeping(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)

	w.repo.list = []domain.Backtest{
		{ID: "old", Status: domain.BacktestSucceeded, FinishedAt: now.Add(-31 * day)},
		{ID: "new", Status: domain.BacktestSucceeded, FinishedAt: now.Add(-29 * day)},
		{ID: "queued", Status: domain.BacktestQueued},
	}

	n, err := w.svc.Prune(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	assert.Len(t, w.repo.list, 2)
}

// An agent names a backtest by its ID alone: the user's, of whichever workflow.
func TestFindByIDAlone(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.svc.deps.Workflows = anyones{w: chain(daily(), buy("10"))}

	b, err := w.svc.Start(ctx, user(), "wa", Ask{From: june1, To: june1.Add(day)})
	require.NoError(t, err)

	got, err := w.svc.Find(ctx, user(), b.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.WorkflowID("wa"), got.WorkflowID)

	_, err = w.svc.Find(ctx, auth.Principal{User: domain.User{ID: "u2"}}, b.ID)
	require.ErrorIs(t, err, domain.ErrNotFound, "another user's is not there for them")

	_, err = w.svc.Find(ctx, user(), "none")
	require.ErrorIs(t, err, domain.ErrNotFound)
}
