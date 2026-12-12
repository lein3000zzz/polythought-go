//go:build db

package postgres_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/crypto"
	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

func TestPushTargets(t *testing.T) {
	ctx := context.Background()
	db := fresh(t)

	keys, err := crypto.ParseStaticKeys("test:" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	require.NoError(t, err)

	repo := postgres.NewPushTargets(db, crypto.NewEnvelope(keys))
	alice := seedUser(t, db, "alice@example.com", domain.RoleUser)
	bob := seedUser(t, db, "bob@example.com", domain.RoleUser)

	phone := domain.PushTarget{
		DeviceID: "dev-1", UserID: alice.ID, Kind: domain.PushFCM, Address: "token-1",
		P256DH: bytes.Repeat([]byte{4}, 65), Auth: bytes.Repeat([]byte{1}, 16), CreatedAt: at, UpdatedAt: at,
	}
	tablet := domain.PushTarget{
		DeviceID: "dev-2", UserID: alice.ID, Kind: domain.PushUnifiedPush, Address: "https://ntfy.example/upAbc",
		P256DH: bytes.Repeat([]byte{4}, 65), Auth: bytes.Repeat([]byte{2}, 16), CreatedAt: at.Add(time.Minute), UpdatedAt: at.Add(time.Minute),
	}

	require.NoError(t, repo.SavePushTarget(ctx, phone))
	require.NoError(t, repo.SavePushTarget(ctx, tablet))

	got, err := repo.PushTargets(ctx, alice.ID)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "dev-1", got[0].DeviceID, "the oldest first")
	assert.Equal(t, phone.Auth, got[0].Auth, "the auth secret, opened")
	assert.Equal(t, domain.PushUnifiedPush, got[1].Kind)
	assert.Equal(t, tablet.Address, got[1].Address)

	var sealed []byte
	require.NoError(t, db.Pool.QueryRow(ctx, `SELECT auth_sealed FROM push_targets WHERE device_id = 'dev-1'`).Scan(&sealed))
	assert.NotContains(t, string(sealed), string(phone.Auth), "sealed at rest")

	t.Run("a phone renews its token", func(t *testing.T) {
		renewed := phone
		renewed.Address, renewed.UpdatedAt = "token-2", at.Add(time.Hour)
		require.NoError(t, repo.SavePushTarget(ctx, renewed))

		got, err := repo.PushTargets(ctx, alice.ID)
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, "token-2", got[0].Address)
		assert.True(t, got[0].CreatedAt.Equal(at), "made when it was first saved")

		// The old token reported gone, after it was renewed, keeps the new one.
		require.NoError(t, repo.DeletePushTarget(ctx, "dev-1", "token-1"))
		got, err = repo.PushTargets(ctx, alice.ID)
		require.NoError(t, err)
		assert.Len(t, got, 2)
	})

	t.Run("another user's device is not taken over", func(t *testing.T) {
		theirs := phone
		theirs.UserID, theirs.Address = bob.ID, "token-bob"
		require.ErrorIs(t, repo.SavePushTarget(ctx, theirs), domain.ErrNotFound)

		got, err := repo.PushTargets(ctx, bob.ID)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("a gone target is dropped", func(t *testing.T) {
		require.NoError(t, repo.DeletePushTarget(ctx, "dev-2", tablet.Address))

		got, err := repo.PushTargets(ctx, alice.ID)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "dev-1", got[0].DeviceID)
	})

	t.Run("they go with their user", func(t *testing.T) {
		_, err := db.Pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, string(alice.ID))
		require.NoError(t, err)

		var n int
		require.NoError(t, db.Pool.QueryRow(ctx, `SELECT count(*) FROM push_targets`).Scan(&n))
		assert.Zero(t, n)
	})
}
