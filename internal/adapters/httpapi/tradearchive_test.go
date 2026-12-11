package httpapi_test

import (
	"context"
	"fmt"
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
	httpapimocks "github.com/lein3000zzz/polythought-go/internal/mocks/httpapi"
)

func TestArchivedTrades(t *testing.T) {
	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	until := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)

	server := func(t *testing.T, archive *httpapimocks.MockTradeArchiveService) *httpapi.Server {
		t.Helper()

		authSvc := httpapimocks.NewMockAuthService(t)
		scoped(authSvc, alice, domain.ScopeRead) // read is enough

		services := httpapi.Services{Auth: authSvc}
		if archive != nil {
			services.TradeArchive = archive
		}

		srv, err := httpapi.New(httpapi.Config{PublicURL: publicURL}, observability.NoopUtility(), services)
		require.NoError(t, err)

		return srv
	}

	t.Run("a page, and how far the archive holds the market", func(t *testing.T) {
		archive := httpapimocks.NewMockTradeArchiveService(t)
		archive.EXPECT().ArchivedTrades(mock.MatchedBy(func(ctx context.Context) bool { return ports.UserOf(ctx) == alice.ID }), ports.ArchiveQuery{
			Market: "0xabc", Since: since, Until: until, Cursor: "c1", Limit: 2, Wait: 20 * time.Second,
		}).Return(ports.ArchivePage{
			Trades: []domain.Trade{{
				MarketID: "0xabc", TokenID: "t1", Outcome: "Yes", Side: domain.SideBuy, Price: decimal.RequireFromString("0.53"),
				Size: decimal.NewFromInt(10), Wallet: "0xw", At: since.Add(time.Hour), TxHash: "0xtx",
			}},
			Next: "c2", Since: since, Until: until, Filling: true, HeldFrom: since.Add(10 * 24 * time.Hour),
		}, nil).Once()

		w := request{
			method: "GET", headers: bearer,
			path: "/api/v1/market-data/markets/0xabc/archived-trades?since=2026-01-01T00:00:00Z&until=2026-02-01T00:00:00Z&limit=2&cursor=c1&wait=20",
		}.do(t, server(t, archive))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.JSONEq(t, `{
			"trades": [{"marketId": "0xabc", "tokenId": "t1", "outcome": "Yes", "side": "buy", "price": "0.53", "size": "10",
				"wallet": "0xw", "at": "2026-01-01T01:00:00Z", "txHash": "0xtx"}],
			"nextCursor": "c2", "since": "2026-01-01T00:00:00Z", "until": "2026-02-01T00:00:00Z",
			"complete": false, "filling": true, "heldFrom": "2026-01-11T00:00:00Z"
		}`, w.Body.String())
	})

	t.Run("off, it says an admin can turn it on", func(t *testing.T) {
		archive := httpapimocks.NewMockTradeArchiveService(t)
		archive.EXPECT().ArchivedTrades(mock.Anything, mock.Anything).Return(ports.ArchivePage{}, domain.ErrTradeArchiveOff).Once()

		w := request{method: "GET", path: "/api/v1/market-data/markets/0xabc/archived-trades?since=2026-01-01T00:00:00Z", headers: bearer}.do(t, server(t, archive))
		assert.Equal(t, http.StatusForbidden, w.Code)
		assert.Contains(t, w.Body.String(), `"trade_archive_off"`)
		assert.Contains(t, w.Body.String(), "an admin can turn it on")
	})

	t.Run("what it refuses before asking", func(t *testing.T) {
		archive := httpapimocks.NewMockTradeArchiveService(t)
		srv := server(t, archive)

		for _, query := range []string{"since=yesterday", "since=2026-01-01T00:00:00Z&until=soon", "since=2026-01-01T00:00:00Z&wait=31", "since=2026-01-01T00:00:00Z&limit=x"} {
			w := request{method: "GET", path: "/api/v1/market-data/markets/0xabc/archived-trades?" + query, headers: bearer}.do(t, srv)
			assert.Equal(t, http.StatusBadRequest, w.Code, query)
		}
	})

	t.Run("refused by the archive", func(t *testing.T) {
		archive := httpapimocks.NewMockTradeArchiveService(t)
		archive.EXPECT().ArchivedTrades(mock.Anything, mock.Anything).Return(ports.ArchivePage{}, fmt.Errorf("%w: since: say from when", domain.ErrInvalidInput)).Once()

		w := request{method: "GET", path: "/api/v1/market-data/markets/0xabc/archived-trades", headers: bearer}.do(t, server(t, archive))
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("none on a server without it", func(t *testing.T) {
		w := request{method: "GET", path: "/api/v1/market-data/markets/0xabc/archived-trades?since=2026-01-01T00:00:00Z", headers: bearer}.do(t, server(t, nil))
		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

func TestTradeArchiveStatus(t *testing.T) {
	for _, tt := range []struct {
		name string
		user domain.User
		code int
	}{
		{name: "admins see what it holds", user: root, code: http.StatusOK},
		{name: "admins only", user: alice, code: http.StatusForbidden},
	} {
		t.Run(tt.name, func(t *testing.T) {
			authSvc := httpapimocks.NewMockAuthService(t)
			withSession(authSvc, tt.user)

			archive := httpapimocks.NewMockTradeArchiveService(t)
			if tt.code == http.StatusOK {
				archive.EXPECT().Status(mock.Anything).Return(ports.ArchiveStatus{
					ArchiveUsage: ports.ArchiveUsage{Markets: 3, Trades: 1000, Bytes: 260_000, Disk: 300_000}, Cap: 1 << 30, Running: 1, Queued: 2,
				}, nil).Once()
			}

			srv, err := httpapi.New(httpapi.Config{PublicURL: publicURL}, observability.NoopUtility(),
				httpapi.Services{Auth: authSvc, TradeArchive: archive})
			require.NoError(t, err)

			w := request{method: "GET", path: "/api/v1/admin/trade-archive", headers: cookie}.do(t, srv)
			require.Equal(t, tt.code, w.Code, w.Body.String())

			if tt.code == http.StatusOK {
				assert.JSONEq(t, `{"markets":3,"trades":1000,"bytes":260000,"disk":300000,"cap":1073741824,"running":1,"queued":2}`, w.Body.String())
			}
		})
	}
}
