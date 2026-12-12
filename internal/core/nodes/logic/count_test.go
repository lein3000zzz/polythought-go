package logic_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/logic"
)

// countRun runs a node as run "ex-<n>" on items, keeping what it logged.
type countRun struct {
	t    *testing.T
	node engine.Node
	n    int
	logs []string
}

func (r *countRun) run(params map[string]any, items ...map[string]any) engine.Ports {
	r.t.Helper()
	r.n++

	in := engine.Ports{}
	for _, j := range items {
		in.Add(engine.DefaultPort, engine.Item{JSON: j})
	}

	out, err := r.node.Run(context.Background(), engine.RunContext{
		ExecutionID: domain.ExecutionID("ex-" + string(rune('0'+r.n))), WorkflowID: "wf-1", NodeID: "count",
		Params: engine.LiteralParams(r.node.Type(), params),
		Log:    func(_, text string) { r.logs = append(r.logs, text) },
	}, in)
	require.NoError(r.t, err)

	return out
}

func claimIDs(items []engine.Item) []domain.ClaimID {
	var out []domain.ClaimID
	for _, it := range items {
		out = append(out, domain.ClaimIDs(it.Claims, "")...)
	}

	return out
}

func TestThrottleCountsFills(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	mem := newMemory()
	r := &countRun{t: t, node: logic.NewThrottle(mem).WithClock(func() time.Time { return now })}

	perTrader := map[string]any{"limit": 1, "per": "24h", "field": "trader.label", "count": logic.CountFilled}

	out := r.run(perTrader, trades[0], trades[2], trades[1])
	assert.Equal(t, []string{"1", "2"}, kept(out, engine.DefaultPort), "one of Alice's, and Bob's")
	assert.Equal(t, []string{"3"}, kept(out, logic.PortLimited), "Alice's second waits on her first")
	assert.Equal(t, []string{"2 items passed pending a fill: each counts once an order placed for it fills."}, r.logs)

	passed := out[engine.DefaultPort]
	require.Len(t, passed[0].Claims, 1)

	c := passed[0].Claims[0]
	assert.Equal(t, domain.Claim{
		ID: c.ID, WorkflowID: "wf-1", NodeID: "count", Key: "Alice", At: now, Until: now.Add(24 * time.Hour),
		State: domain.ClaimPending,
	}, c, "which node, which key, and when")
	assert.Empty(t, out[logic.PortLimited][0].Claims, "a limited item claims nothing")

	alice, bob := c.ID, passed[1].Claims[0].ID

	// The run ends; Alice's order rests, Bob's was refused.
	_, err := mem.EndRun(ctx, "ex-1")
	require.NoError(t, err)
	require.NoError(t, mem.Release(ctx, []domain.ClaimID{bob}))

	now = now.Add(time.Hour)
	out = r.run(perTrader, trades[0], trades[1])
	assert.Equal(t, []string{"2"}, kept(out, engine.DefaultPort), "Bob's place came free")
	assert.Equal(t, []string{"1"}, kept(out, logic.PortLimited), "Alice's order still rests: it counts, pending")

	// Alice's fills 30 hours on: it counts from then, for a day.
	now = now.Add(29 * time.Hour)
	require.NoError(t, mem.Commit(ctx, []domain.ClaimID{alice}, now))

	out = r.run(perTrader, trades[0])
	assert.Equal(t, []string{"1"}, kept(out, logic.PortLimited), "counted from when it filled")

	now = now.Add(24*time.Hour + time.Second)
	out = r.run(perTrader, trades[0])
	assert.Equal(t, []string{"1"}, kept(out, engine.DefaultPort), "a day after it filled, room again")

	t.Run("when it passes, as before", func(t *testing.T) {
		r := &countRun{t: t, node: logic.NewThrottle(newMemory()).WithClock(func() time.Time { return now })}

		out := r.run(map[string]any{"limit": 1, "field": "trader.label"}, trades[0], trades[1])
		assert.Equal(t, []string{"1", "2"}, kept(out, engine.DefaultPort))
		assert.Empty(t, claimIDs(out[engine.DefaultPort]), "nothing to claim: they counted as they passed")
		assert.Empty(t, r.logs)

		out = r.run(map[string]any{"limit": 1, "field": "trader.label", "count": logic.CountPassed}, trades[0])
		assert.Equal(t, []string{"1"}, kept(out, logic.PortLimited))
	})

	t.Run("another count fails the node", func(t *testing.T) {
		node := logic.NewThrottle(newMemory())

		_, err := node.Run(ctx, engine.RunContext{
			WorkflowID: "wf-1", NodeID: "count",
			Params: engine.LiteralParams(node.Type(), map[string]any{"limit": 1, "count": "sometimes"}),
		}, engine.Ports{engine.DefaultPort: {{JSON: trades[0]}}})
		require.ErrorIs(t, err, engine.ErrInvalidParam)
	})
}

func TestDedupeCountsFills(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	mem := newMemory()
	r := &countRun{t: t, node: logic.NewDedupe(mem).WithClock(func() time.Time { return now })}

	byID := map[string]any{"field": "id", "forget": "1h", "count": logic.CountFilled}

	out := r.run(byID, trades[0], trades[1], trades[0])
	assert.Equal(t, []string{"1", "2"}, kept(out, engine.DefaultPort), "a repeat within the run is dropped")
	assert.Equal(t, []string{"2 items passed pending a fill: each counts once an order placed for it fills."}, r.logs)

	first, second := out[engine.DefaultPort][0].Claims, out[engine.DefaultPort][1].Claims
	require.Len(t, first, 1)
	require.Len(t, second, 1)
	assert.Equal(t, "1", first[0].Key)
	assert.Equal(t, now.Add(time.Hour), first[0].Until)

	_, err := mem.EndRun(ctx, "ex-1")
	require.NoError(t, err)

	// 1's order rests; 2's was refused, and its claim released.
	require.NoError(t, mem.Release(ctx, domain.ClaimIDs(second, "")))

	now = now.Add(2 * time.Hour)
	out = r.run(byID, trades[0], trades[1])
	assert.Equal(t, []string{"2"}, kept(out, engine.DefaultPort), "2 is new again; 1 is seen while its order rests")

	// 1's order fills; an hour after, it is new again.
	require.NoError(t, mem.Commit(ctx, domain.ClaimIDs(first, ""), now))

	out = r.run(byID, trades[0])
	assert.Empty(t, kept(out, engine.DefaultPort))

	now = now.Add(time.Hour + time.Second)
	out = r.run(byID, trades[0])
	assert.Equal(t, []string{"1"}, kept(out, engine.DefaultPort))

	t.Run("when it passes, as before", func(t *testing.T) {
		r := &countRun{t: t, node: logic.NewDedupe(newMemory()).WithClock(func() time.Time { return now })}

		out := r.run(map[string]any{"field": "id"}, trades[0], trades[0])
		assert.Equal(t, []string{"1"}, kept(out, engine.DefaultPort))
		assert.Empty(t, claimIDs(out[engine.DefaultPort]))
		assert.Empty(t, r.logs)
	})
}
