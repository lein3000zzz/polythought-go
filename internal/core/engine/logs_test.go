package engine_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
)

// logged runs a workflow whose node logs what lines says for its items, failing after
// when fail is set, and gives the node's run.
func logged(t *testing.T, fail bool, lines func(rc engine.RunContext, n int)) domain.NodeRun {
	t.Helper()

	r := engine.NewRegistry()
	require.NoError(t, r.RegisterTrigger(fakeTrigger{typ: engine.NodeType{Name: "test.trigger", Outputs: mainPorts()}}))
	require.NoError(t, r.RegisterNode(fakeNode{
		typ: engine.NodeType{Name: "test.logs", Inputs: mainPorts(), Outputs: mainPorts()},
		run: func(_ context.Context, rc engine.RunContext, in engine.Ports) (engine.Ports, error) {
			lines(rc, len(in[engine.DefaultPort]))

			if fail {
				return nil, errBoom
			}

			return in, nil
		},
	}))
	require.NoError(t, r.RegisterNode(fakeNode{
		typ: engine.NodeType{Name: "test.quiet", Inputs: mainPorts(), Outputs: mainPorts()},
		run: func(_ context.Context, _ engine.RunContext, in engine.Ports) (engine.Ports, error) { return in, nil },
	}))

	ex, err := engine.NewExecutor(observability.NoopUtility(), r, engine.WithClock(tickingClock()))
	require.NoError(t, err)

	w := domain.Workflow{
		ID:          "wf",
		Nodes:       []domain.NodeSpec{trigger(), spec("logs", "test.logs", nil), spec("quiet", "test.quiet", nil)},
		Connections: []domain.Connection{mainLink("trigger", "logs"), mainLink("logs", "quiet")},
	}

	res, _ := ex.Execute(context.Background(), w, "trigger", fired(item("n", 1), item("n", 2)))

	for _, run := range res.Execution.Runs {
		switch run.NodeID {
		case "trigger":
			assert.Nil(t, run.Logs, "a trigger logs nothing")
		case "quiet":
			assert.Nil(t, run.Logs, "a node that logged nothing keeps nothing")
		}
	}

	for _, run := range res.Execution.Runs {
		if run.NodeID == "logs" {
			return run
		}
	}

	t.Fatal("the node did not run")

	return domain.NodeRun{}
}

func TestNodeRunLogs(t *testing.T) {
	t.Parallel()

	t.Run("kept on the run, in order, with or without samples", func(t *testing.T) {
		t.Parallel()

		run := logged(t, false, func(rc engine.RunContext, n int) {
			rc.Log("log", fmt.Sprintf("got %d items", n))
			rc.Log("warn", "thin book")
			rc.Log("debug", "a level it does not know")
		})

		assert.Equal(t, []domain.LogLine{
			{Level: "log", Text: "got 2 items"}, {Level: "warn", Text: "thin book"}, {Level: "log", Text: "a level it does not know"},
		}, run.Logs)
	})

	t.Run("kept when the node fails", func(t *testing.T) {
		t.Parallel()

		run := logged(t, true, func(rc engine.RunContext, _ int) { rc.Log("error", "about to fail") })

		assert.Equal(t, domain.NodeRunFailed, run.Status)
		assert.Equal(t, []domain.LogLine{{Level: "error", Text: "about to fail"}}, run.Logs)
	})

	t.Run("each line cut short", func(t *testing.T) {
		t.Parallel()

		long := strings.Repeat("é", domain.MaxLogText+10)
		run := logged(t, false, func(rc engine.RunContext, _ int) {
			rc.Log("log", long)
			rc.Log("log", strings.Repeat("a", domain.MaxLogText))
		})

		require.Len(t, run.Logs, 2)
		assert.Equal(t, domain.MaxLogText, utf8.RuneCountInString(run.Logs[0].Text), "characters, not bytes")
		assert.True(t, strings.HasSuffix(run.Logs[0].Text, "é…"))
		assert.Equal(t, strings.Repeat("a", domain.MaxLogText), run.Logs[1].Text, "a line that fits is kept whole")
	})

	t.Run("the first 100 lines, then how many more", func(t *testing.T) {
		t.Parallel()

		run := logged(t, false, func(rc engine.RunContext, _ int) {
			for i := range 250 {
				rc.Log("log", fmt.Sprint(i))
			}
		})

		require.Len(t, run.Logs, 101)
		assert.Equal(t, "99", run.Logs[99].Text)
		assert.Equal(t, domain.LogLine{Level: "info", Text: "… and 150 more lines, not kept"}, run.Logs[100])
	})

	t.Run("one more line is kept as it is, as the runtime's own note of what it dropped", func(t *testing.T) {
		t.Parallel()

		run := logged(t, false, func(rc engine.RunContext, _ int) {
			for i := range 100 {
				rc.Log("log", fmt.Sprint(i))
			}

			rc.Log("info", "… and 7 more lines, not kept")
		})

		require.Len(t, run.Logs, 101)
		assert.Equal(t, domain.LogLine{Level: "info", Text: "… and 7 more lines, not kept"}, run.Logs[100])
	})
}
