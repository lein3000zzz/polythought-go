//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An agent backtests a workflow over MCP, as test_workflow's big sibling: it starts one,
// waits for its end, reads its report and runs, and compares it with another. The workflow
// logs once an hour and reads nothing of Polymarket, so it runs anywhere.
func TestAgentBacktestsOverMCP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	base := env("E2E_BASE_URL", "http://localhost:3100")
	b := signIn(t, base)
	suffix := fmt.Sprintf("%d", time.Now().UnixNano()%1_000_000_000)

	var wf struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}

	b.call(http.MethodPost, "/api/v1/workflows", map[string]any{
		"name": "Backtested by an agent " + suffix,
		"nodes": []map[string]any{
			{"id": "every", "type": "trigger.schedule", "params": map[string]any{"mode": "every", "interval": "1h"}, "position": map[string]any{"x": 0, "y": 0}},
			{"id": "log", "type": "output.log", "position": map[string]any{"x": 300, "y": 0}},
		},
		"connections": []map[string]string{{"from": "every", "fromPort": "main", "to": "log", "toPort": "main"}},
	}, http.StatusCreated, &wf)

	defer b.call(http.MethodDelete, "/api/v1/workflows/"+wf.ID, nil, http.StatusNoContent, nil)

	// A token that reads and builds, as a script's agent has.
	var token struct {
		Token string `json:"token"`
	}

	b.call(http.MethodPost, "/api/v1/tokens", map[string]any{"name": "backtests " + suffix, "scopes": []string{"read", "build"}},
		http.StatusCreated, &token)

	agent, err := mcp.NewClient(&mcp.Implementation{Name: "go-sdk-e2e-backtests", Version: "1"}, nil).Connect(ctx,
		&mcp.StreamableClientTransport{Endpoint: base + "/mcp", HTTPClient: &http.Client{Transport: bearer(token.Token)}}, nil)
	require.NoError(t, err)

	defer func() { _ = agent.Close() }()

	// Days two and three back: their prices are a minute apart.
	midnight := time.Now().UTC().Truncate(24 * time.Hour)
	day := func(back int) (string, string) {
		from := midnight.Add(-time.Duration(back) * 24 * time.Hour)
		return from.Format(time.RFC3339), from.Add(24 * time.Hour).Format(time.RFC3339)
	}

	from, to := day(2)

	started := tool(ctx, t, agent, "backtest_workflow", map[string]any{
		"id": wf.ID, "from": from, "to": to, "cash": "500", "version": wf.Version,
	})
	assert.Contains(t, []any{"queued", "running"}, started["status"], "it returns at once")
	assert.Contains(t, started["next"], "get_backtest")

	first := ended(ctx, t, agent, started["id"].(string))

	summary := first["summary"].(map[string]any)
	assert.Equal(t, 24.0, summary["runs"], "once an hour for a day")
	assert.Equal(t, 60.0, summary["grainSeconds"])
	assert.Equal(t, "500.00", summary["startCash"])

	report := first["report"].(map[string]any)
	assert.Equal(t, "0.00", report["pnl"].(map[string]any)["total"])
	assert.Equal(t, 24.0, report["runs"].(map[string]any)["succeeded"])
	assert.Equal(t, 0.0, report["tradesTotal"], "it made no trades")
	assert.Empty(t, report["trades"])

	// Its runs, a page at a time; get_execution reads one, on the workflow.
	runs := tool(ctx, t, agent, "get_backtest_runs", map[string]any{"id": started["id"], "limit": 5})
	assert.Equal(t, wf.ID, runs["workflow"])
	require.Len(t, runs["runs"], 5)
	assert.NotEmpty(t, runs["next"])

	run := runs["runs"].([]any)[0].(map[string]any)
	assert.Equal(t, "succeeded", run["status"])

	exec := tool(ctx, t, agent, "get_execution", map[string]any{"workflow": wf.ID, "execution": run["id"]})
	assert.Equal(t, "succeeded", exec["status"])
	assert.NotNil(t, exec["test"], "a backtest's run, kept as a test run is")

	// Another day with other cash, then the two side by side.
	from, to = day(3)
	other := tool(ctx, t, agent, "backtest_workflow", map[string]any{"id": wf.ID, "from": from, "to": to, "cash": "250"})
	ended(ctx, t, agent, other["id"].(string))

	cmp := tool(ctx, t, agent, "compare_backtests", map[string]any{"a": started["id"], "b": other["id"]})

	var kinds []any
	for _, d := range cmp["differences"].([]any) {
		kinds = append(kinds, d.(map[string]any)["kind"])
	}

	assert.Contains(t, kinds, "cash")
	assert.Contains(t, kinds, "period")
	assert.NotEmpty(t, cmp["said"])

	// Both are listed, the newest first, and the user sees them too.
	listed := tool(ctx, t, agent, "list_backtests", map[string]any{"workflow": wf.ID})
	require.Len(t, listed["backtests"], 2)
	assert.Equal(t, other["id"], listed["backtests"].([]any)[0].(map[string]any)["id"])

	var page struct {
		Backtests []struct {
			ID string `json:"id"`
		} `json:"backtests"`
	}
	b.call(http.MethodGet, "/api/v1/workflows/"+wf.ID+"/backtests", nil, http.StatusOK, &page)
	assert.Len(t, page.Backtests, 2)

	// One that ended stays as it is.
	assert.Equal(t, "succeeded", tool(ctx, t, agent, "cancel_backtest", map[string]any{"id": started["id"]})["status"])
}

// ended is a backtest once get_backtest says it succeeded, waiting as an agent does.
func ended(ctx context.Context, t *testing.T, agent *mcp.ClientSession, id string) map[string]any {
	t.Helper()

	for {
		got := tool(ctx, t, agent, "get_backtest", map[string]any{"id": id, "wait": 50})

		switch got["status"] {
		case "queued", "running":
			require.NoError(t, ctx.Err(), "the backtest never ended")
			continue
		}

		require.Equal(t, "succeeded", got["status"], got["error"])

		return got
	}
}
