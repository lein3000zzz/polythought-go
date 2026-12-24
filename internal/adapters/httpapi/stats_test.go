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
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/stats"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
	httpapimocks "github.com/lein3000zzz/polythought-go/internal/mocks/httpapi"
)

func TestWorkflowsStats(t *testing.T) {
	at := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	o := stats.Overview{
		Workflows: []stats.Workflow{
			{
				ID: "wf-1", Name: "copy Alice", Active: true, Mode: domain.ModeLive,
				Trading: &trading.Result{
					Mode: domain.ModePaper, Profit: decimal.RequireFromString("12.4"), Realized: decimal.RequireFromString("10"),
					Unrealized: decimal.RequireFromString("2.4"), Positions: 3, Volume: decimal.RequireFromString("90"), Orders: 7, Wins: 2, Closed: 4,
				},
				High:  &stats.Extreme{Profit: decimal.RequireFromString("18.2"), At: at.Add(-time.Hour)},
				Low:   &stats.Extreme{Profit: decimal.RequireFromString("-3"), At: at.Add(-2 * time.Hour)},
				Today: &stats.Today{Known: true, Profit: decimal.RequireFromString("-0.5"), From: at.Add(-12 * time.Hour)},
				Runs: domain.RunStats{
					WorkflowID: "wf-1", Day: domain.RunCounts{Runs: 4, Failed: 1}, Week: domain.RunCounts{Runs: 30, Failed: 2},
					Last: &domain.LastRun{ID: "ex-9", Status: domain.ExecutionFailed, StartedAt: at},
				},
			},
			{ID: "wf-2", Name: "alert", Runs: domain.RunStats{WorkflowID: "wf-2"}},
			{ID: "wf-3", Name: "new", Mode: domain.ModePaper, Trading: &trading.Result{Mode: domain.ModePaper}, Today: &stats.Today{}},
		},
		Traders: []trading.TraderResult{{
			Mode: domain.ModePaper, Trader: "0x00000000000000000000000000000000000000a1", Label: "Alice", Workflows: 2,
			Profit: decimal.RequireFromString("3"), Realized: decimal.RequireFromString("2"), Unrealized: decimal.RequireFromString("1"),
			Positions: 1, Volume: decimal.RequireFromString("40"), Orders: 4, Wins: 1, Closed: 2,
		}},
		Paper: stats.Totals{Workflows: 1, Profit: decimal.RequireFromString("12.4"), Today: stats.TodayTotal{Unknown: 1}},
		Day:   domain.RunCounts{Runs: 4, Failed: 1}, Week: domain.RunCounts{Runs: 30, Failed: 2}, At: at,
		DayStart: at.Add(-12 * time.Hour), Zone: "Europe/London",
	}

	t.Run("each workflow, and the totals apart", func(t *testing.T) {
		authSvc := httpapimocks.NewMockAuthService(t)
		withSession(authSvc, alice)

		svc := httpapimocks.NewMockStatsService(t)
		svc.EXPECT().Overview(mock.Anything, mock.MatchedBy(func(p auth.Principal) bool { return p.User.ID == alice.ID }), "Europe/London").Return(o, nil)

		srv, err := httpapi.New(httpapi.Config{PublicURL: publicURL}, observability.NoopUtility(), httpapi.Services{Auth: authSvc, Stats: svc})
		require.NoError(t, err)

		w := request{method: "GET", path: "/api/v1/workflows/stats?tz=Europe/London", headers: cookie}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		zero := `{"workflows":0,"profit":"0","realized":"0","unrealized":"0","positions":0,"unpriced":0,"volume":"0","orders":0,"wins":0,"closed":0,"today":{"known":true,"profit":"0","unknown":0}}`
		assert.JSONEq(t, `{
			"workflows": [
				{"id":"wf-1","name":"copy Alice","active":true,"mode":"live","today":{"known":true,"profit":"-0.5","from":"2026-10-28T00:00:00Z"},
				 "trading":{"mode":"paper","profit":"12.4","realized":"10","unrealized":"2.4","positions":3,"unpriced":0,"volume":"90","orders":7,"wins":2,"closed":4},
				 "high":{"profit":"18.2","at":"2026-10-28T11:00:00Z"},"low":{"profit":"-3","at":"2026-10-28T10:00:00Z"},
				 "runs":{"day":{"runs":4,"failed":1},"week":{"runs":30,"failed":2},"last":{"id":"ex-9","status":"failed","startedAt":"2026-10-28T12:00:00Z"}}},
				{"id":"wf-2","name":"alert","active":false,"mode":"none","runs":{"day":{"runs":0,"failed":0},"week":{"runs":0,"failed":0}}},
				{"id":"wf-3","name":"new","active":false,"mode":"paper","today":{"known":false},
				 "trading":{"mode":"paper","profit":"0","realized":"0","unrealized":"0","positions":0,"unpriced":0,"volume":"0","orders":0,"wins":0,"closed":0},
				 "runs":{"day":{"runs":0,"failed":0},"week":{"runs":0,"failed":0}}}
			],
			"traders":[{"mode":"paper","trader":"0x00000000000000000000000000000000000000a1","label":"Alice","workflows":2,
				"profit":"3","realized":"2","unrealized":"1","positions":1,"volume":"40","orders":4,"wins":1,"closed":2}],
			"paper":{"workflows":1,"profit":"12.4","realized":"0","unrealized":"0","positions":0,"unpriced":0,"volume":"0","orders":0,"wins":0,"closed":0,"today":{"known":false,"unknown":1}},
			"live":`+zero+`,
			"day":{"runs":4,"failed":1},"week":{"runs":30,"failed":2},"at":"2026-10-28T12:00:00Z",
			"dayStart":"2026-10-28T00:00:00Z","timeZone":"Europe/London"
		}`, w.Body.String())
	})

	t.Run("no such time zone: refused, saying so", func(t *testing.T) {
		authSvc := httpapimocks.NewMockAuthService(t)
		withSession(authSvc, alice)

		// The service itself, which reads the zone before anything else.
		srv, err := httpapi.New(httpapi.Config{PublicURL: publicURL}, observability.NoopUtility(),
			httpapi.Services{Auth: authSvc, Stats: stats.New(stats.Deps{})})
		require.NoError(t, err)

		w := request{method: "GET", path: "/api/v1/workflows/stats?tz=Mars/Olympus", headers: cookie}.do(t, srv)
		assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "is not a time zone")
	})

	t.Run("a token with read may ask, and stats is no workflow's ID", func(t *testing.T) {
		authSvc := httpapimocks.NewMockAuthService(t)
		scoped(authSvc, alice, domain.ScopeRead)

		svc := httpapimocks.NewMockStatsService(t)
		svc.EXPECT().Overview(mock.Anything, mock.Anything, "").Return(stats.Overview{}, nil)

		srv, err := httpapi.New(httpapi.Config{PublicURL: publicURL}, observability.NoopUtility(), httpapi.Services{Auth: authSvc, Stats: svc})
		require.NoError(t, err)

		w := request{method: "GET", path: "/api/v1/workflows/stats", headers: bearer}.do(t, srv)
		assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	})
}

func TestInstanceStats(t *testing.T) {
	at := time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)
	zero := `{"workflows":0,"profit":"0","realized":"0","unrealized":"0","positions":0,"unpriced":0,"volume":"0","orders":0,"wins":0,"closed":0,"today":{"known":true,"profit":"0","unknown":0}}`

	t.Run("every user's, added up", func(t *testing.T) {
		authSvc := httpapimocks.NewMockAuthService(t)
		withSession(authSvc, root)

		svc := httpapimocks.NewMockStatsService(t)
		svc.EXPECT().Instance(mock.Anything, mock.MatchedBy(func(p auth.Principal) bool { return p.User.ID == root.ID }), "Asia/Tokyo").Return(stats.Instance{
			Users: []stats.UserTotals{{
				User: alice, Workflows: 3, Active: 2, Paper: stats.Totals{Workflows: 1, Profit: decimal.RequireFromString("12.4")},
				Day: domain.RunCounts{Runs: 4, Failed: 1}, Week: domain.RunCounts{Runs: 30, Failed: 2},
			}},
			Paper: stats.Totals{Workflows: 1, Profit: decimal.RequireFromString("12.4")},
			Day:   domain.RunCounts{Runs: 4, Failed: 1}, Week: domain.RunCounts{Runs: 30, Failed: 2}, At: at,
			DayStart: at.Add(-21 * time.Hour), Zone: "Asia/Tokyo",
		}, nil)

		srv, err := httpapi.New(httpapi.Config{PublicURL: publicURL}, observability.NoopUtility(), httpapi.Services{Auth: authSvc, Stats: svc})
		require.NoError(t, err)

		w := request{method: "GET", path: "/api/v1/admin/stats?tz=Asia/Tokyo", headers: cookie}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		paper := `{"workflows":1,"profit":"12.4","realized":"0","unrealized":"0","positions":0,"unpriced":0,"volume":"0","orders":0,"wins":0,"closed":0,"today":{"known":true,"profit":"0","unknown":0}}`
		assert.JSONEq(t, `{
			"users":[{"id":"u-1","email":"alice@example.com","role":"user","disabled":false,"workflows":3,"active":2,
				"paper":`+paper+`,"live":`+zero+`,"day":{"runs":4,"failed":1},"week":{"runs":30,"failed":2}}],
			"paper":`+paper+`,"live":`+zero+`,
			"day":{"runs":4,"failed":1},"week":{"runs":30,"failed":2},"at":"2026-10-28T12:00:00Z",
			"dayStart":"2026-10-27T15:00:00Z","timeZone":"Asia/Tokyo"
		}`, w.Body.String())
	})

	t.Run("one user's, as their dashboard has it", func(t *testing.T) {
		authSvc := httpapimocks.NewMockAuthService(t)
		withSession(authSvc, root)

		svc := httpapimocks.NewMockStatsService(t)
		svc.EXPECT().OverviewOf(mock.Anything, mock.Anything, alice.ID, "UTC").Return(alice, stats.Overview{
			Workflows: []stats.Workflow{{ID: "wf-1", Name: "copy Alice", Runs: domain.RunStats{WorkflowID: "wf-1"}}}, At: at, DayStart: at.Add(-12 * time.Hour), Zone: "UTC",
		}, nil)

		srv, err := httpapi.New(httpapi.Config{PublicURL: publicURL}, observability.NoopUtility(), httpapi.Services{Auth: authSvc, Stats: svc})
		require.NoError(t, err)

		w := request{method: "GET", path: "/api/v1/admin/stats/users/u-1?tz=UTC", headers: cookie}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.JSONEq(t, `{"id":"u-1","email":"alice@example.com","stats":{
			"workflows":[{"id":"wf-1","name":"copy Alice","active":false,"mode":"none","runs":{"day":{"runs":0,"failed":0},"week":{"runs":0,"failed":0}}}],
			"traders":[],"paper":`+zero+`,"live":`+zero+`,"day":{"runs":0,"failed":0},"week":{"runs":0,"failed":0},"at":"2026-10-28T12:00:00Z",
			"dayStart":"2026-10-28T00:00:00Z","timeZone":"UTC"
		}}`, w.Body.String())
	})

	t.Run("not for users, nor for tokens without admin", func(t *testing.T) {
		authSvc := httpapimocks.NewMockAuthService(t)
		withSession(authSvc, alice)

		svc := httpapimocks.NewMockStatsService(t)
		svc.EXPECT().Instance(mock.Anything, mock.Anything, "").Return(stats.Instance{}, domain.ErrForbidden)

		srv, err := httpapi.New(httpapi.Config{PublicURL: publicURL}, observability.NoopUtility(), httpapi.Services{Auth: authSvc, Stats: svc})
		require.NoError(t, err)

		w := request{method: "GET", path: "/api/v1/admin/stats", headers: cookie}.do(t, srv)
		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

		tokenAuth := httpapimocks.NewMockAuthService(t)
		scoped(tokenAuth, root, domain.ScopeRead)

		srv, err = httpapi.New(httpapi.Config{PublicURL: publicURL}, observability.NoopUtility(),
			httpapi.Services{Auth: tokenAuth, Stats: httpapimocks.NewMockStatsService(t)})
		require.NoError(t, err)

		w = request{method: "GET", path: "/api/v1/admin/stats", headers: bearer}.do(t, srv)
		assert.Equal(t, http.StatusForbidden, w.Code, "read is not admin: "+w.Body.String())
	})
}
