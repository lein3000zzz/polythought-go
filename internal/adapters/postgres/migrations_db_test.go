//go:build db

package postgres

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres/pgtest"
)

// TestEmailVerificationMigration checks that accounts from before email verification
// count as verified (D167), so turning it on locks none of them out.
func TestEmailVerificationMigration(t *testing.T) {
	ctx := context.Background()

	pg, err := pgtest.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pg.Terminate(ctx) })

	db, err := Open(ctx, pg.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close(ctx) })

	fsys, err := fs.Sub(migrationFiles, "migrations")
	require.NoError(t, err)

	provider, err := goose.NewProvider(goose.DialectPostgres, db.SQL, fsys)
	require.NoError(t, err)

	_, err = provider.UpTo(ctx, 21)
	require.NoError(t, err)

	created := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	_, err = db.SQL.ExecContext(ctx, `INSERT INTO users (id, email, email_normalized, password_hash, role, created_at, updated_at)
		VALUES ('0192f0c4-0000-7000-8000-000000000001', 'old@example.com', 'old@example.com', 'x', 'user', $1, $1)`, created)
	require.NoError(t, err)

	_, err = provider.UpTo(ctx, 22)
	require.NoError(t, err)

	var verified time.Time
	require.NoError(t, db.SQL.QueryRowContext(ctx, `SELECT email_verified_at FROM users WHERE email = 'old@example.com'`).Scan(&verified))
	assert.True(t, verified.Equal(created), "verified as of when it was made")
}

// TestLiveTradingMigration checks that holdings from before live trading get their owner
// from their workflow, as those of workflows deleted later need it (D199).
func TestLiveTradingMigration(t *testing.T) {
	ctx := context.Background()

	pg, err := pgtest.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pg.Terminate(ctx) })

	db, err := Open(ctx, pg.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close(ctx) })

	fsys, err := fs.Sub(migrationFiles, "migrations")
	require.NoError(t, err)

	provider, err := goose.NewProvider(goose.DialectPostgres, db.SQL, fsys)
	require.NoError(t, err)

	_, err = provider.UpTo(ctx, 23)
	require.NoError(t, err)

	const (
		user     = "0192f0c4-0000-7000-8000-000000000001"
		workflow = "0192f0c4-0000-7000-8000-000000000002"
	)

	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	_, err = db.SQL.ExecContext(ctx, `INSERT INTO users (id, email, email_normalized, password_hash, role, created_at, updated_at)
		VALUES ($1, 'old@example.com', 'old@example.com', 'x', 'user', $2, $2)`, user, now)
	require.NoError(t, err)
	_, err = db.SQL.ExecContext(ctx, `INSERT INTO workflows (id, owner_id, name, active, definition, version, created_at, updated_at)
		VALUES ($1, $2, 'copy', false, '{}', 1, $3, $3)`, workflow, user, now)
	require.NoError(t, err)
	_, err = db.SQL.ExecContext(ctx, `INSERT INTO holdings (workflow_id, mode, token_id, shares, cost, realized, updated_at)
		VALUES ($1, 'paper', 't-yes', 10, 5.5, 0, $2)`, workflow, now)
	require.NoError(t, err)

	_, err = provider.UpTo(ctx, 24)
	require.NoError(t, err)

	var owner string
	require.NoError(t, db.SQL.QueryRowContext(ctx, `SELECT owner_id FROM holdings WHERE workflow_id = $1`, workflow).Scan(&owner))
	assert.Equal(t, user, owner)

	_, err = provider.DownTo(ctx, 23)
	require.NoError(t, err, "and back")
}

// TestInviteUsesMigration checks that an invite used before invites admitted more than
// one sign-up keeps its sign-up, and is used up (D371); and that going back keeps it.
func TestInviteUsesMigration(t *testing.T) {
	ctx := context.Background()

	pg, err := pgtest.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pg.Terminate(ctx) })

	db, err := Open(ctx, pg.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close(ctx) })

	fsys, err := fs.Sub(migrationFiles, "migrations")
	require.NoError(t, err)

	provider, err := goose.NewProvider(goose.DialectPostgres, db.SQL, fsys)
	require.NoError(t, err)

	_, err = provider.UpTo(ctx, 36)
	require.NoError(t, err)

	at := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	_, err = db.SQL.ExecContext(ctx, `INSERT INTO users (id, email, email_normalized, password_hash, role, created_at, updated_at, email_verified_at)
		VALUES ('0192f0c4-0000-7000-8000-000000000001', 'joiner@example.com', 'joiner@example.com', 'x', 'user', $1, $1, $1)`, at)
	require.NoError(t, err)
	_, err = db.SQL.ExecContext(ctx, `INSERT INTO invites (id, code_hash, created_at, expires_at, used_by, used_at) VALUES
		('0192f0c4-0000-7000-8000-0000000000a1', 'used', $1, $2, '0192f0c4-0000-7000-8000-000000000001', $1),
		('0192f0c4-0000-7000-8000-0000000000a2', 'open', $1, $2, NULL, NULL)`, at, at.Add(time.Hour))
	require.NoError(t, err)

	_, err = provider.UpTo(ctx, 37)
	require.NoError(t, err)

	uses := map[string]int{}
	rows, err := db.SQL.QueryContext(ctx, `SELECT code_hash, uses, max_uses FROM invites`)
	require.NoError(t, err)

	for rows.Next() {
		var (
			code      string
			used, max int
		)

		require.NoError(t, rows.Scan(&code, &used, &max))
		assert.Equal(t, 1, max)
		uses[code] = used
	}

	require.NoError(t, rows.Err())
	assert.Equal(t, map[string]int{"used": 1, "open": 0}, uses)

	var who string
	require.NoError(t, db.SQL.QueryRowContext(ctx, `SELECT user_id FROM invite_uses WHERE invite_id = '0192f0c4-0000-7000-8000-0000000000a1'`).Scan(&who))
	assert.Equal(t, "0192f0c4-0000-7000-8000-000000000001", who)

	_, err = provider.DownTo(ctx, 36)
	require.NoError(t, err)

	require.NoError(t, db.SQL.QueryRowContext(ctx, `SELECT used_by FROM invites WHERE code_hash = 'used'`).Scan(&who))
	assert.Equal(t, "0192f0c4-0000-7000-8000-000000000001", who)
}

// TestDevicesMigrationDown checks that taking devices away keeps the held actions decided
// on a phone, as decided in the app, and that they come back cleanly.
func TestDevicesMigrationDown(t *testing.T) {
	ctx := context.Background()

	pg, err := pgtest.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pg.Terminate(ctx) })

	db, err := Open(ctx, pg.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close(ctx) })

	fsys, err := fs.Sub(migrationFiles, "migrations")
	require.NoError(t, err)

	provider, err := goose.NewProvider(goose.DialectPostgres, db.SQL, fsys)
	require.NoError(t, err)

	_, err = provider.UpTo(ctx, 76)
	require.NoError(t, err)

	created := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	_, err = db.SQL.ExecContext(ctx, `INSERT INTO users (id, email, email_normalized, password_hash, role, created_at, updated_at)
		VALUES ('0192f0c4-0000-7000-8000-000000000001', 'a@example.com', 'a@example.com', 'x', 'user', $1, $1)`, created)
	require.NoError(t, err)

	_, err = db.SQL.ExecContext(ctx, `INSERT INTO confirmations (id, owner_id, kind, scopes, what, payload, status, created_at, expires_at,
		decided_at, decided_via) VALUES ('0192f0c4-0000-7000-8000-0000000000c1', '0192f0c4-0000-7000-8000-000000000001', 'kill_off', '{}',
		'Turn your kill switch off', '{}', 'confirmed', $1, $1, $1, 'phone')`, created)
	require.NoError(t, err)

	_, err = db.SQL.ExecContext(ctx, `INSERT INTO devices (id, user_id, name, platform, signing_key, created_at, last_seen_at, refreshed_at)
		VALUES ('0192f0c4-0000-7000-8000-0000000000d1', '0192f0c4-0000-7000-8000-000000000001', 'Pixel', 'android', 'KEY', $1, $1, $1)`, created)
	require.NoError(t, err)

	_, err = provider.DownTo(ctx, 75)
	require.NoError(t, err)

	var via string
	require.NoError(t, db.SQL.QueryRowContext(ctx, `SELECT decided_via FROM confirmations`).Scan(&via))
	assert.Equal(t, "app", via)

	_, err = provider.UpTo(ctx, 76)
	require.NoError(t, err)
}

// TestPushTargetDevicesMigration checks that push targets come to belong to their devices:
// those of no device, a revoked one or another user's are dropped, device_id takes the type
// of devices.id, and a target goes with its device. Down and up again, a target stays.
func TestPushTargetDevicesMigration(t *testing.T) {
	ctx := context.Background()

	pg, err := pgtest.Start(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pg.Terminate(ctx) })

	db, err := Open(ctx, pg.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close(ctx) })

	fsys, err := fs.Sub(migrationFiles, "migrations")
	require.NoError(t, err)

	provider, err := goose.NewProvider(goose.DialectPostgres, db.SQL, fsys)
	require.NoError(t, err)

	_, err = provider.UpTo(ctx, 77)
	require.NoError(t, err)

	const (
		alice   = "0192f0c4-0000-7000-8000-000000000001"
		bob     = "0192f0c4-0000-7000-8000-000000000002"
		phone   = "0192f0c4-0000-7000-8000-0000000000d1" // alice's
		revoked = "0192f0c4-0000-7000-8000-0000000000d2" // alice's, revoked
		bobs    = "0192f0c4-0000-7000-8000-0000000000d3"
		none    = "0192f0c4-0000-7000-8000-0000000000d4" // no device
	)

	created := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	exec := func(query string, args ...any) {
		t.Helper()

		_, err := db.SQL.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}

	for _, u := range []string{alice, bob} {
		exec(`INSERT INTO users (id, email, email_normalized, password_hash, role, created_at, updated_at)
			VALUES ($1, $2, $2, 'x', 'user', $3, $3)`, u, u+"@example.com", created)
	}

	device := func(id, user string, revokedAt any) {
		exec(`INSERT INTO devices (id, user_id, name, platform, signing_key, created_at, last_seen_at, refreshed_at, revoked_at)
			VALUES ($1, $2, 'Pixel', 'android', 'KEY', $3, $3, $3, $4)`, id, user, created, revokedAt)
	}

	device(phone, alice, nil)
	device(revoked, alice, created)
	device(bobs, bob, nil)

	target := func(deviceID, user string) {
		exec(`INSERT INTO push_targets (device_id, user_id, kind, address, p256dh, auth_sealed, created_at, updated_at)
			VALUES ($1, $2, 'fcm', $3, '\x04', '\x00', $4, $4)`, deviceID, user, "token-"+deviceID, created)
	}

	target(phone, alice)                  // kept
	target(revoked, alice)                // a revoked phone's
	target(bobs, alice)                   // another user's phone
	target(none, alice)                   // of no device
	target("dev-1", alice)                // not even an ID a device may have
	target(strings.ToUpper(phone), alice) // the phone's ID written otherwise: as uuids, the two would be one

	_, err = provider.UpTo(ctx, 78)
	require.NoError(t, err)

	left := func() []string {
		t.Helper()

		rows, err := db.SQL.QueryContext(ctx, `SELECT device_id::text FROM push_targets ORDER BY device_id`)
		require.NoError(t, err)

		defer func() { _ = rows.Close() }()

		var ids []string

		for rows.Next() {
			var id string
			require.NoError(t, rows.Scan(&id))
			ids = append(ids, id)
		}

		require.NoError(t, rows.Err())

		return ids
	}

	assert.Equal(t, []string{phone}, left())

	typeOf := func(table string) string {
		t.Helper()

		var dataType string
		require.NoError(t, db.SQL.QueryRowContext(ctx, `SELECT data_type FROM information_schema.columns
			WHERE table_name = $1 AND column_name = $2`, table, map[string]string{"devices": "id", "push_targets": "device_id"}[table]).Scan(&dataType))

		return dataType
	}

	assert.Equal(t, "uuid", typeOf("push_targets"))
	assert.Equal(t, typeOf("devices"), typeOf("push_targets"), "the type of devices.id")

	var onDelete string
	require.NoError(t, db.SQL.QueryRowContext(ctx, `SELECT confdeltype FROM pg_constraint
		WHERE conrelid = 'push_targets'::regclass AND confrelid = 'devices'::regclass AND contype = 'f'`).Scan(&onDelete))
	assert.Equal(t, "c", onDelete, "ON DELETE CASCADE")

	_, err = db.SQL.ExecContext(ctx, `INSERT INTO push_targets (device_id, user_id, kind, address, p256dh, auth_sealed, created_at, updated_at)
		VALUES ($1, $2, 'fcm', 'token', '\x04', '\x00', $3, $3)`, none, alice, created)
	require.Error(t, err, "no target of no device")

	_, err = provider.DownTo(ctx, 77)
	require.NoError(t, err)

	assert.Equal(t, []string{phone}, left(), "kept, as text")
	assert.Equal(t, "text", typeOf("push_targets"))

	_, err = provider.UpTo(ctx, 78)
	require.NoError(t, err)
	assert.Equal(t, []string{phone}, left(), "kept again")

	exec(`DELETE FROM devices WHERE id = $1`, phone)
	assert.Empty(t, left(), "gone with its device")
}
