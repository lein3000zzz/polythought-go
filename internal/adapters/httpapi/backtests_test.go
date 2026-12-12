package httpapi_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/httpapi"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/backtests"
	httpapimocks "github.com/lein3000zzz/polythought-go/internal/mocks/httpapi"
)

func TestBacktestRoutes(t *testing.T) {
	from := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(7 * 24 * time.Hour)

	server := func(t *testing.T, svc *httpapimocks.MockBacktestService, scopes ...domain.Scope) *httpapi.Server {
		t.Helper()

		authSvc := httpapimocks.NewMockAuthService(t)
		scoped(authSvc, alice, scopes...)

		services := httpapi.Services{Auth: authSvc}
		if svc != nil {
			services.Backtests = svc
		}

		srv, err := httpapi.New(httpapi.Config{PublicURL: publicURL}, observability.NoopUtility(), services)
		require.NoError(t, err)

		return srv
	}

	running := domain.Backtest{
		ID: "b1", WorkflowID: "wf1", OwnerID: alice.ID, Workflow: domain.Workflow{Version: 3}, From: from, To: to,
		Cash: decimal.NewFromInt(1000), Status: domain.BacktestRunning, CreatedAt: from,
		StartedAt: to.Add(time.Hour), Progress: domain.BacktestProgress{At: from.Add(42 * time.Hour), Runs: 12},
		Summary: &domain.BacktestSummary{
			StartCash: decimal.NewFromInt(1000), Cash: decimal.RequireFromString("880.5"), EndEquity: decimal.RequireFromString("1012.345"),
			PnL: decimal.RequireFromString("12.345"), Runs: 12, Orders: 12, Fills: 11, Payouts: 1, Grain: 5 * time.Minute,
			Flags: []domain.BacktestFlag{{Kind: domain.FlagAssumedFill, NodeID: "buy", Text: "Filled at the price.", Count: 11}},
		},
	}

	t.Run("it starts one, queued", func(t *testing.T) {
		svc := httpapimocks.NewMockBacktestService(t)
		svc.EXPECT().Start(mock.Anything, mock.Anything, domain.WorkflowID("wf1"), backtests.Ask{
			From: from, To: to, Cash: decimal.RequireFromString("250.5"), Version: 3,
		}).Return(domain.Backtest{ID: "b1", WorkflowID: "wf1", Workflow: domain.Workflow{Version: 3}, From: from, To: to,
			Cash: decimal.RequireFromString("250.5"), Status: domain.BacktestQueued, CreatedAt: to}, nil).Once()

		w := request{
			method: "POST", path: "/api/v1/workflows/wf1/backtests", headers: bearer,
			body: `{"from":"2026-06-01T00:00:00Z","to":"2026-06-08T00:00:00Z","cash":"250.5","version":3}`,
		}.do(t, server(t, svc, domain.ScopeBuild))
		require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
		assert.JSONEq(t, `{
			"id": "b1", "workflowId": "wf1", "workflowName": "", "workflowVersion": 3, "from": "2026-06-01T00:00:00Z", "to": "2026-06-08T00:00:00Z",
			"cash": "250.5", "status": "queued", "createdAt": "2026-06-08T00:00:00Z", "progress": {"percent": 0, "runs": 0}
		}`, w.Body.String())
	})

	t.Run("a token needs build to start one", func(t *testing.T) {
		w := request{
			method: "POST", path: "/api/v1/workflows/wf1/backtests", headers: bearer,
			body: `{"from":"2026-06-01T00:00:00Z","to":"2026-06-08T00:00:00Z"}`,
		}.do(t, server(t, httpapimocks.NewMockBacktestService(t), domain.ScopeRead))
		assert.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("it says what keeps a workflow from it", func(t *testing.T) {
		svc := httpapimocks.NewMockBacktestService(t)
		svc.EXPECT().Start(mock.Anything, mock.Anything, domain.WorkflowID("wf1"), mock.Anything).
			Return(domain.Backtest{}, domain.ErrNotBacktestable).Once()

		w := request{
			method: "POST", path: "/api/v1/workflows/wf1/backtests", headers: bearer,
			body: `{"from":"2026-06-01T00:00:00Z","to":"2026-06-08T00:00:00Z"}`,
		}.do(t, server(t, svc, domain.ScopeBuild))
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), `"not_backtestable"`)
	})

	t.Run("its status, progress and summary", func(t *testing.T) {
		svc := httpapimocks.NewMockBacktestService(t)
		svc.EXPECT().Get(mock.Anything, mock.Anything, domain.WorkflowID("wf1"), domain.BacktestID("b1")).Return(running, nil).Once()

		w := request{method: "GET", path: "/api/v1/workflows/wf1/backtests/b1", headers: bearer}.do(t, server(t, svc, domain.ScopeRead))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.JSONEq(t, `{
			"id": "b1", "workflowId": "wf1", "workflowName": "", "workflowVersion": 3, "from": "2026-06-01T00:00:00Z", "to": "2026-06-08T00:00:00Z",
			"cash": "1000", "status": "running", "createdAt": "2026-06-01T00:00:00Z", "startedAt": "2026-06-08T01:00:00Z",
			"progress": {"at": "2026-06-02T18:00:00Z", "percent": 25, "runs": 12},
			"summary": {
				"startCash": "1000", "cash": "880.50", "endEquity": "1012.35", "pnl": "12.35", "runs": 12, "orders": 12,
				"fills": 11, "payouts": 1, "grainSeconds": 300,
				"flags": [{"kind": "assumedFill", "nodeId": "buy", "text": "Filled at the price.", "count": 11}]
			}
		}`, w.Body.String())
	})

	t.Run("a list, cancelling, and the runs", func(t *testing.T) {
		svc := httpapimocks.NewMockBacktestService(t)
		svc.EXPECT().List(mock.Anything, mock.Anything, domain.WorkflowID("wf1"), ports.PageFilter{Limit: 5}).
			Return(ports.Page[domain.Backtest]{Items: []domain.Backtest{running}, NextCursor: "b0"}, nil).Once()
		svc.EXPECT().Cancel(mock.Anything, mock.Anything, domain.WorkflowID("wf1"), domain.BacktestID("b1")).Return(running, nil).Once()

		run := domain.NewExecution("e1", "wf1", "every", from)
		run.Test = &domain.TestRun{Backtest: "b1"}
		svc.EXPECT().Runs(mock.Anything, mock.Anything, domain.WorkflowID("wf1"), domain.BacktestID("b1"), backtests.RunQuery{}).
			Return(ports.Page[domain.Execution]{Items: []domain.Execution{run}}, nil).Once()

		srv := server(t, svc, domain.ScopeBuild)

		w := request{method: "GET", path: "/api/v1/workflows/wf1/backtests?limit=5", headers: bearer}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), `"nextCursor":"b0"`)

		w = request{method: "POST", path: "/api/v1/workflows/wf1/backtests/b1/cancel", headers: bearer}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		w = request{method: "GET", path: "/api/v1/workflows/wf1/backtests/b1/runs", headers: bearer}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), `"backtestId":"b1"`, "each run says it is the backtest's")
	})

	t.Run("without backtests there are none", func(t *testing.T) {
		w := request{method: "GET", path: "/api/v1/workflows/wf1/backtests", headers: bearer}.do(t, server(t, nil, domain.ScopeRead))
		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}
