package httpapi_test

import (
	"encoding/csv"
	"net/http"
	"strings"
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

func TestBacktestReportRoutes(t *testing.T) {
	from := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(7 * 24 * time.Hour)
	dec := decimal.RequireFromString

	server := func(t *testing.T, svc *httpapimocks.MockBacktestService, scopes ...domain.Scope) *httpapi.Server {
		t.Helper()

		authSvc := httpapimocks.NewMockAuthService(t)
		scoped(authSvc, alice, scopes...)

		srv, err := httpapi.New(httpapi.Config{PublicURL: publicURL}, observability.NoopUtility(),
			httpapi.Services{Auth: authSvc, Backtests: svc})
		require.NoError(t, err)

		return srv
	}

	done := domain.Backtest{
		ID: "b1", WorkflowID: "wf1", OwnerID: alice.ID, Workflow: domain.Workflow{Name: "Spreads", Version: 3}, From: from, To: to,
		Cash: dec("1000"), Status: domain.BacktestSucceeded, CreatedAt: from, FinishedAt: to,
		Summary: &domain.BacktestSummary{
			StartCash: dec("1000"), Cash: dec("900"), EndEquity: dec("1050"), PnL: dec("50"), Runs: 3, Grain: 5 * time.Minute,
			Flags: []domain.BacktestFlag{{Kind: domain.FlagAssumedFill, NodeID: "buy", Text: "Filled at the price.", Count: 4}},
		},
	}

	report := backtests.Report{
		Backtest: done,
		Equity: []domain.EquityPoint{
			{At: from, Cash: dec("1000"), Equity: dec("1000")}, {At: to, Cash: dec("900"), Equity: dec("1050")},
		},
		Report: &domain.BacktestReport{
			PnL: domain.BacktestPnL{Total: dec("50"), Realized: dec("30"), Unrealized: dec("20"), Fees: dec("1.234"), Return: dec("5")},
			Drawdown: domain.Drawdown{
				Dollars: dec("40"), Percent: dec("3.8095"), High: dec("1050"), Low: dec("1010"), Start: from.Add(time.Hour),
				Bottom: from.Add(2 * time.Hour),
			},
			Trades: []domain.BacktestTrade{{
				MarketID: "m1", TokenID: "yes", Question: "=cmd()", Outcome: "Yes", Opened: from, Closed: from.Add(time.Hour),
				ClosedBy: domain.ClosedByPayout, Bought: dec("100"), Sold: dec("100"), Cost: dec("40"), Proceeds: dec("100"),
				PnL: dec("60"),
			}},
			TradeStats: domain.TradeStats{Closed: 1, Wins: 1, WinRate: dec("100"), AvgWin: dec("60")},
			Markets:    []domain.MarketResult{{MarketID: "m1", Question: "Will it rain?", Trades: 1, PnL: dec("60")}},
			Exposure:   domain.Exposure{Dollars: dec("40"), Percent: dec("4"), At: from},
			Runs:       domain.RunTally{Total: 3, Succeeded: 2, Failed: 1, Skipped: 1, SkippedNodes: 2},
			Sent:       []domain.SentTally{{NodeID: "tell", Kind: domain.SentTelegram, Count: 3}},
			OrdersKept: 2,
		},
	}

	t.Run("a report", func(t *testing.T) {
		svc := httpapimocks.NewMockBacktestService(t)
		svc.EXPECT().Report(mock.Anything, mock.Anything, domain.WorkflowID("wf1"), domain.BacktestID("b1")).Return(report, nil).Once()

		w := request{method: "GET", path: "/api/v1/workflows/wf1/backtests/b1/report", headers: bearer}.do(t, server(t, svc, domain.ScopeRead))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		body := w.Body.String()
		for _, want := range []string{
			`"workflowName":"Spreads"`,
			`"pnl":{"total":"50.00","realized":"30.00","unrealized":"20.00","fees":"1.23","returnPercent":"5.00"}`,
			`"drawdown":{"dollars":"40.00","percent":"3.81","high":"1050.00","low":"1010.00","start":"2026-06-01T01:00:00Z","bottom":"2026-06-01T02:00:00Z"}`,
			`"closedBy":"payout","open":false`,
			`"tradeStats":{"closed":1,"open":0,"wins":1,"losses":0,"winRatePercent":"100.00","avgWin":"60.00","avgLoss":"0.00","openPnl":"0.00"}`,
			`"exposure":{"dollars":"40.00","percent":"4.00","at":"2026-06-01T00:00:00Z"}`,
			`"approximations":{"grainSeconds":300,"lagSeconds":300,"flags":[{"kind":"assumedFill","nodeId":"buy","text":"Filled at the price.","count":4}]}`,
			`"runs":{"total":3,"succeeded":2,"failed":1,"cancelled":0,"skipped":1,"skippedNodes":2}`,
			`"sent":[{"nodeId":"tell","kind":"telegram","count":3}]`,
			`{"at":"2026-06-08T00:00:00Z","cash":"900.00","equity":"1050.00","normalized":"1.05"}`,
		} {
			assert.Contains(t, body, want)
		}
	})

	t.Run("runs by outcome and simulated time", func(t *testing.T) {
		svc := httpapimocks.NewMockBacktestService(t)
		svc.EXPECT().Runs(mock.Anything, mock.Anything, domain.WorkflowID("wf1"), domain.BacktestID("b1"), backtests.RunQuery{
			PageFilter: ports.PageFilter{Limit: 20}, Outcome: "failed", From: from, To: from.Add(24 * time.Hour),
		}).Return(ports.Page[domain.Execution]{Items: []domain.Execution{}}, nil).Once()

		srv := server(t, svc, domain.ScopeRead)

		w := request{
			method: "GET", headers: bearer,
			path: "/api/v1/workflows/wf1/backtests/b1/runs?outcome=failed&from=2026-06-01T00:00:00Z&to=2026-06-02T00:00:00Z&limit=20",
		}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		w = request{method: "GET", path: "/api/v1/workflows/wf1/backtests/b1/runs?from=yesterday", headers: bearer}.do(t, srv)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("what it would have sent", func(t *testing.T) {
		svc := httpapimocks.NewMockBacktestService(t)
		svc.EXPECT().Sent(mock.Anything, mock.Anything, domain.WorkflowID("wf1"), domain.BacktestID("b1"), ports.SentFilter{
			NodeID: "tell", Kind: "telegram",
		}).Return(ports.Page[domain.BacktestSent]{Items: []domain.BacktestSent{{
			Run: "e1", Sent: domain.Sent{NodeID: "tell", Kind: domain.SentTelegram, To: "your Telegram", Payload: []byte(`{"text":"Bought"}`), At: from},
		}}, NextCursor: "e1.1"}, nil).Once()

		w := request{method: "GET", path: "/api/v1/workflows/wf1/backtests/b1/sent?node=tell&kind=telegram", headers: bearer}.
			do(t, server(t, svc, domain.ScopeRead))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.JSONEq(t, `{"items": [{"runId": "e1", "sent": {
			"nodeId": "tell", "kind": "telegram", "to": "your Telegram", "payload": {"text": "Bought"}, "at": "2026-06-01T00:00:00Z"
		}}], "nextCursor": "e1.1"}`, w.Body.String())
	})

	t.Run("a CSV of its trades, formulas kept text", func(t *testing.T) {
		svc := httpapimocks.NewMockBacktestService(t)
		svc.EXPECT().Export(mock.Anything, mock.Anything, domain.WorkflowID("wf1"), domain.BacktestID("b1"), "trades").
			Return(backtests.Table{Name: "trades", Columns: []string{"opened", "question", "pnl", "open"}, Rows: [][]any{
				{from, "=cmd()", dec("60"), false},
			}}, nil).Once()

		w := request{method: "GET", path: "/api/v1/workflows/wf1/backtests/b1/csv/trades", headers: bearer}.do(t, server(t, svc, domain.ScopeRead))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, "text/csv; charset=utf-8", string(w.Header().Get("Content-Type")))
		assert.Equal(t, `attachment; filename="backtest-b1-trades.csv"`, string(w.Header().Get("Content-Disposition")))

		rows, err := csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
		require.NoError(t, err)
		assert.Equal(t, [][]string{{"opened", "question", "pnl", "open"}, {"2026-06-01T00:00:00Z", "'=cmd()", "60", "false"}}, rows)
	})

	t.Run("a CSV of one not ended", func(t *testing.T) {
		svc := httpapimocks.NewMockBacktestService(t)
		svc.EXPECT().Export(mock.Anything, mock.Anything, domain.WorkflowID("wf1"), domain.BacktestID("b1"), "orders").
			Return(backtests.Table{}, domain.ErrConflict).Once()

		w := request{method: "GET", path: "/api/v1/workflows/wf1/backtests/b1/csv/orders", headers: bearer}.do(t, server(t, svc, domain.ScopeRead))
		assert.Equal(t, http.StatusConflict, w.Code)
	})

	t.Run("saved as a dataset, with the data scope", func(t *testing.T) {
		svc := httpapimocks.NewMockBacktestService(t)
		svc.EXPECT().SaveAsDataset(mock.Anything, mock.Anything, domain.WorkflowID("wf1"), domain.BacktestID("b1"), "equity", "spreads-equity").
			Return(domain.Dataset{Name: "spreads-equity", Rows: 2, CreatedAt: to, UpdatedAt: to}, nil).Once()

		req := request{
			method: "POST", path: "/api/v1/workflows/wf1/backtests/b1/dataset", headers: bearer,
			body: `{"table":"equity","name":"spreads-equity"}`,
		}

		w := req.do(t, server(t, svc, domain.ScopeData))
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), `"name":"spreads-equity"`)
		assert.Contains(t, w.Body.String(), `"rows":2`)

		w = req.do(t, server(t, httpapimocks.NewMockBacktestService(t), domain.ScopeRead, domain.ScopeBuild))
		assert.Equal(t, http.StatusForbidden, w.Code, "a token needs the data scope")
	})

	t.Run("datasets off for the user", func(t *testing.T) {
		svc := httpapimocks.NewMockBacktestService(t)
		svc.EXPECT().SaveAsDataset(mock.Anything, mock.Anything, domain.WorkflowID("wf1"), domain.BacktestID("b1"), "trades", "t").
			Return(domain.Dataset{}, domain.ErrDataOff).Once()

		w := request{
			method: "POST", path: "/api/v1/workflows/wf1/backtests/b1/dataset", headers: bearer, body: `{"table":"trades","name":"t"}`,
		}.do(t, server(t, svc, domain.ScopeData))
		assert.Equal(t, http.StatusForbidden, w.Code)
		assert.Contains(t, w.Body.String(), `"data_off"`)
	})

	t.Run("two compared, without their trades", func(t *testing.T) {
		other := report
		other.Backtest.ID, other.Backtest.Cash = "b2", dec("500")

		svc := httpapimocks.NewMockBacktestService(t)
		svc.EXPECT().Compare(mock.Anything, mock.Anything, domain.BacktestID("b1"), domain.BacktestID("b2")).Return(backtests.Comparison{
			A: report, B: other, Differences: []backtests.Difference{{Kind: backtests.DiffCash, Text: "They started with different cash."}},
		}, nil).Once()

		srv := server(t, svc, domain.ScopeRead)

		w := request{method: "GET", path: "/api/v1/backtests/compare?a=b1&b=b2", headers: bearer}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		body := w.Body.String()
		assert.Contains(t, body, `"differences":[{"kind":"cash","text":"They started with different cash."}]`)
		assert.Contains(t, body, `"trades":[]`)
		assert.NotContains(t, body, `"=cmd()"`)
		assert.Contains(t, body, `"normalized":"2.1"`, "B's equity over its own starting cash")

		w = request{method: "GET", path: "/api/v1/backtests/compare?a=b1", headers: bearer}.do(t, srv)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("every backtest of the user's", func(t *testing.T) {
		svc := httpapimocks.NewMockBacktestService(t)
		svc.EXPECT().Mine(mock.Anything, mock.Anything, ports.PageFilter{Limit: 2}).
			Return(ports.Page[domain.Backtest]{Items: []domain.Backtest{done}, NextCursor: "b0"}, nil).Once()

		w := request{method: "GET", path: "/api/v1/backtests?limit=2", headers: bearer}.do(t, server(t, svc, domain.ScopeRead))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), `"workflowName":"Spreads"`)
		assert.Contains(t, w.Body.String(), `"nextCursor":"b0"`)
	})
}
