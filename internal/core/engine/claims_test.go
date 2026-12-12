package engine_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// claimOf is the claim test.claim gives an item: by its id.
func claimOf(id string) domain.Claim {
	return domain.Claim{
		ID: domain.ClaimID("c-" + id), WorkflowID: "wf-1", NodeID: "claim", Key: id,
		At: waitNow, Until: waitNow.Add(time.Hour), State: domain.ClaimPending,
	}
}

// ends hears of the runs that ended.
type ends struct {
	mu   sync.Mutex
	runs []domain.ExecutionID
}

func (e *ends) RunEnded(_ context.Context, w domain.WorkflowID, run domain.ExecutionID) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if w == "wf-1" {
		e.runs = append(e.runs, run)
	}
}

func (e *ends) got() []domain.ExecutionID {
	e.mu.Lock()
	defer e.mu.Unlock()

	return append([]domain.ExecutionID(nil), e.runs...)
}

type claimDeps struct {
	waits *memWaits
	ends  *ends
	seen  map[domain.NodeID][]engine.Item // what each capture node got
}

// claimingExecutor runs the fake nodes, and: test.claim, which gives each item a claim;
// test.fresh, which makes its items anew, naming no source; test.join, which makes one
// item of all; and captures, which keep what they get.
func claimingExecutor(t *testing.T) (*engine.Executor, claimDeps) {
	t.Helper()

	r := testRegistry(t)
	require.NoError(t, r.RegisterNode(pauser{}))

	d := claimDeps{waits: &memWaits{recs: map[domain.ExecutionID]ports.WaitRecord{}}, ends: &ends{}, seen: map[domain.NodeID][]engine.Item{}}

	for _, n := range []fakeNode{
		{
			typ: engine.NodeType{Name: "test.claim", Inputs: mainPorts(), Outputs: mainPorts()},
			run: eachItem(func(_ engine.RunContext, _ engine.Params, it engine.Item, out engine.Ports, src engine.ItemRef) error {
				id, _ := it.JSON["id"].(string)
				out.Add(engine.DefaultPort, engine.Item{JSON: it.JSON, Source: []engine.ItemRef{src}, Claims: []domain.Claim{claimOf(id)}})

				return nil
			}),
		},
		{
			typ: engine.NodeType{Name: "test.fresh", Inputs: mainPorts(), Outputs: mainPorts()},
			run: eachItem(func(_ engine.RunContext, _ engine.Params, it engine.Item, out engine.Ports, _ engine.ItemRef) error {
				out.Add(engine.DefaultPort, engine.Item{JSON: map[string]any{"made": it.JSON["id"]}})
				return nil
			}),
		},
		{
			typ: engine.NodeType{Name: "test.join", Inputs: mainPorts(), Outputs: mainPorts()},
			run: func(_ context.Context, _ engine.RunContext, in engine.Ports) (engine.Ports, error) {
				var refs []engine.ItemRef
				for i := range in[engine.DefaultPort] {
					refs = append(refs, engine.ItemRef{Port: engine.DefaultPort, Index: i})
				}

				return engine.Ports{engine.DefaultPort: {{JSON: map[string]any{"joined": len(refs)}, Source: refs}}}, nil
			},
		},
		{
			typ: engine.NodeType{Name: "test.keep", Inputs: mainPorts(), Outputs: mainPorts()},
			run: func(_ context.Context, rc engine.RunContext, in engine.Ports) (engine.Ports, error) {
				d.seen[rc.NodeID] = append(d.seen[rc.NodeID], in[engine.DefaultPort]...)
				return nil, nil
			},
		},
	} {
		require.NoError(t, r.RegisterNode(n))
	}

	ex, err := engine.NewExecutor(observability.NoopUtility(), r,
		engine.WithClock(func() time.Time { return waitNow }),
		engine.WithExecutionIDs(func() domain.ExecutionID { return "ex-1" }),
		engine.WithWaits(d.waits, func() engine.WaitLimits { return engine.WaitLimits{} }),
		engine.WithRunEnds(d.ends),
	)
	require.NoError(t, err)

	return ex, d
}

func claimsOf(items []engine.Item) [][]domain.ClaimID {
	out := make([][]domain.ClaimID, len(items))
	for i, it := range items {
		out[i] = domain.ClaimIDs(it.Claims, "")
	}

	return out
}

// A claim rides with its item through the nodes that say where their items came from:
// passed on, routed, merged, failed to the error port, or joined with others. A node that
// makes its items anew drops it.
func TestClaimsRideWithItems(t *testing.T) {
	ex, d := claimingExecutor(t)

	w := domain.Workflow{
		ID: "wf-1", OwnerID: "alice",
		Nodes: []domain.NodeSpec{
			trigger(),
			spec("claim", "test.claim", nil),
			spec("pass", "test.pass", map[string]any{"tag": "on"}),
			spec("if", "test.if", map[string]any{"threshold": "5"}),
			spec("merge", "test.merge", nil),
			{ID: "fail", Type: "test.fail", ContinueOnFail: true},
			spec("passed", "test.keep", nil),
			spec("failed", "test.keep", nil),
			spec("join", "test.join", nil),
			spec("joined", "test.keep", nil),
			spec("fresh", "test.fresh", nil),
			spec("made", "test.keep", nil),
		},
		Connections: []domain.Connection{
			mainLink("trigger", "claim"), mainLink("claim", "pass"), mainLink("pass", "if"),
			link("if", "true", "merge", "a"), link("if", "false", "merge", "b"),
			mainLink("merge", "fail"), mainLink("fail", "passed"), link("fail", engine.ErrorPort, "failed", engine.DefaultPort),
			mainLink("claim", "join"), mainLink("join", "joined"),
			mainLink("claim", "fresh"), mainLink("fresh", "made"),
		},
	}

	res, err := ex.Execute(context.Background(), w, "trigger", fired(
		item("id", "a", "v", 9), item("id", "b", "v", 1, "bad", true), item("id", "c", "v", 2),
	))
	require.NoError(t, err)
	require.Equal(t, domain.ExecutionSucceeded, res.Execution.Status, res.Execution.Error)

	assert.Equal(t, [][]domain.ClaimID{{"c-a"}, {"c-c"}}, claimsOf(d.seen["passed"]), "through pass, if and merge")
	assert.Equal(t, [][]domain.ClaimID{{"c-b"}}, claimsOf(d.seen["failed"]), "to the error port too")
	assert.Equal(t, [][]domain.ClaimID{{"c-a", "c-b", "c-c"}}, claimsOf(d.seen["joined"]), "one item of three takes all three")
	assert.Equal(t, [][]domain.ClaimID{nil, nil, nil}, claimsOf(d.seen["made"]), "items made anew have none")

	for _, it := range res.Outputs["claim"][engine.DefaultPort] {
		assert.Len(t, it.Claims, 1, "the items given on are never written to")
	}

	assert.Equal(t, []domain.ExecutionID{"ex-1"}, d.ends.got(), "the run ended: its claims are let go")
}

// A claim waits with its item, and comes back with it.
func TestClaimsWaitWithItems(t *testing.T) {
	ctx := context.Background()
	ex, d := claimingExecutor(t)

	w := domain.Workflow{
		ID: "wf-1", OwnerID: "alice",
		Nodes: []domain.NodeSpec{
			trigger(), spec("claim", "test.claim", nil), spec("pause", "test.pause", nil), spec("after", "test.keep", nil),
		},
		Connections: []domain.Connection{mainLink("trigger", "claim"), mainLink("claim", "pause"), mainLink("pause", "after")},
	}

	res, err := ex.Execute(ctx, w, "trigger", fired(item("id", "a")))
	require.NoError(t, err)
	require.Equal(t, domain.ExecutionWaiting, res.Execution.Status)
	assert.Empty(t, d.ends.got(), "a run that waits has not ended: it holds its claims")

	rec, err := d.waits.Take(ctx, "alice", "ex-1")
	require.NoError(t, err)

	res, err = ex.Continue(ctx, rec, engine.Resumption{Payload: map[string]any{"answer": "yes"}})
	require.NoError(t, err)
	require.Equal(t, domain.ExecutionSucceeded, res.Execution.Status, res.Execution.Error)

	require.Len(t, d.seen["after"], 1)
	assert.Equal(t, []domain.Claim{claimOf("a")}, d.seen["after"][0].Claims, "kept in the wait")
	assert.Equal(t, []domain.ExecutionID{"ex-1"}, d.ends.got(), "ended once it carried on")

	t.Run("a wait cancelled ends the run", func(t *testing.T) {
		ex, d := claimingExecutor(t)

		_, err := ex.Execute(ctx, w, "trigger", fired(item("id", "a")))
		require.NoError(t, err)

		rec, err := d.waits.Take(ctx, "alice", "ex-1")
		require.NoError(t, err)

		_, err = ex.Cancel(ctx, rec, "cancelled by you")
		require.NoError(t, err)
		assert.Equal(t, []domain.ExecutionID{"ex-1"}, d.ends.got())
	})

	t.Run("a test run's end is no one's to hear", func(t *testing.T) {
		ex, d := claimingExecutor(t)

		res, err := ex.Execute(ctx, w, "trigger", fired(item("id", "a")), engine.InSandbox(&box{answer: map[string]any{"answer": "yes"}}))
		require.NoError(t, err)
		require.Equal(t, domain.ExecutionSucceeded, res.Execution.Status, res.Execution.Error)
		assert.Empty(t, d.ends.got())
	})
}
