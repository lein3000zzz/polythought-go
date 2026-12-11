package engine_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// box is a sandbox that answers as told and keeps its notes.
type box struct {
	answer map[string]any
	notes  []string
	seen   domain.NodeID // the node its sandbox's context named, at the last answer
}

func (b *box) Capture(domain.Sent) {}

func (b *box) Note(_ domain.NodeID, text string) { b.notes = append(b.notes, text) }

func (b *box) Answer(node domain.NodeID, _ *ports.WaitQuestion, _ *ports.WaitTask) (map[string]any, bool, error) {
	b.seen = node
	return b.answer, b.answer != nil, nil
}

func (b *box) Report(context.Context) *domain.TestRun {
	return &domain.TestRun{Notes: []domain.TestNote{{NodeID: "pause", Text: "reported"}}}
}

func TestSandboxNeverWaits(t *testing.T) {
	ctx := context.Background()
	ex, d := waitingExecutor(t, engine.WaitLimits{})
	sb := &box{answer: map[string]any{"answer": "yes"}}

	res, err := ex.Execute(ctx, pausing(), "trigger", fired(item("v", 1)), engine.InSandbox(sb))
	require.NoError(t, err)

	e := res.Execution
	assert.Equal(t, domain.ExecutionSucceeded, e.Status, e.Error)
	assert.Equal(t, domain.NodeRunSucceeded, runStatuses(e)["after"], "it went on with the answer given")
	require.Len(t, *d.captured, 1)
	assert.Equal(t, "yes", (*d.captured)[0].JSON["answer"])
	assert.Equal(t, domain.NodeID("pause"), sb.seen)

	assert.Empty(t, d.waits.recs, "nothing waits")
	assert.Empty(t, *d.notified, "nobody is told of a test run")
	require.NotNil(t, d.saves.last["ex-1"].Test, "it is kept as a test run")
	assert.Equal(t, "reported", e.Test.Notes[0].Text)
}

func TestSandboxStopsWithNoAnswer(t *testing.T) {
	ex, d := waitingExecutor(t, engine.WaitLimits{})

	res, err := ex.Execute(context.Background(), pausing(), "trigger", fired(item("v", 1)), engine.InSandbox(&box{}))
	require.NoError(t, err)

	e := res.Execution
	assert.Equal(t, domain.ExecutionCancelled, e.Status)
	assert.Contains(t, e.Error, `stopped at node "pause"`)
	assert.Equal(t, domain.NodeRunCancelled, runStatuses(e)["pause"])
	assert.Empty(t, d.waits.recs)
	assert.Empty(t, *d.notified)
}
