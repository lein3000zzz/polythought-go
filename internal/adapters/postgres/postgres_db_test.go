//go:build db

// Tests against a real Postgres in Docker. Run with `make test-db`.

package postgres_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres"
	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres/pgtest"
)

func TestMigrate(t *testing.T) {
	ctx := context.Background()

	pg, err := pgtest.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pg.Terminate(ctx) })

	db, err := postgres.Open(ctx, pg.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close(ctx) })

	tests := []struct {
		name        string
		wantApplied []int64
	}{
		{name: "fresh database gets every migration", wantApplied: []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39, 40, 41, 42, 43, 44, 45, 46, 47, 48, 49, 50, 51, 52, 53, 54, 55, 56, 57, 58, 59, 60, 61, 62, 63, 64, 65, 66, 67, 68, 69, 70, 71, 72, 73, 74, 75, 76, 77, 78, 79, 80}},
		{name: "second run is a no-op", wantApplied: []int64{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			applied, err := db.Migrate(ctx)
			require.NoError(t, err)
			assert.Equal(t, tt.wantApplied, applied)
		})
	}

	t.Run("schema is in place", func(t *testing.T) {
		var tables []string

		rows, err := db.Pool.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = 'public' ORDER BY tablename`)
		require.NoError(t, err)

		for rows.Next() {
			var name string
			require.NoError(t, rows.Scan(&name))
			tables = append(tables, name)
		}

		require.NoError(t, rows.Err())
		assert.Equal(t, []string{
			"agent_usage", "api_tokens", "approval_setups", "archive_markets", "archive_spans", "archive_tokens", "archive_trades", "backtest_equity", "backtests", "confirmations", "credentials", "custom_nodes", "dataset_rows", "dataset_stages", "datasets", "device_nonces", "device_pairing_codes", "device_tokens", "devices", "email_tokens", "executions", "goose_db_version", "holdings", "invite_uses", "invites", "join_requests", "market_quotes", "mcp_sessions", "model_keys", "models", "node_memory", "notification_prefs", "oauth_clients", "oauth_codes", "oauth_grants", "oauth_tokens", "order_fills", "orders", "paper_accounts", "plugin_audit", "plugin_keys", "plugin_settings", "plugin_store", "plugin_users", "plugin_versions", "plugins", "pnl_extremes", "pnl_marks", "polymarket_credentials", "push_targets", "quote_tokens", "release_notices", "schedule_fires", "session_keys", "sessions", "settings", "settings_audit", "task_parts", "telegram_link_codes", "telegram_links", "templates", "users", "waits", "wallets", "workflow_hooks", "workflow_switches", "workflow_trading", "workflows",
		}, tables)
	})

	t.Run("open rejects a bad dsn", func(t *testing.T) {
		_, err := postgres.Open(ctx, "postgres://nobody@127.0.0.1:1/none?connect_timeout=1")
		assert.Error(t, err)
	})
}
