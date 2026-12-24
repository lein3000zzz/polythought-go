//go:build db

package postgres_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"sync"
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
	devices := postgres.NewDevices(db)
	alice := seedUser(t, db, "alice@example.com", domain.RoleUser)
	bob := seedUser(t, db, "bob@example.com", domain.RoleUser)

	device := func(user domain.UserID, name string) domain.Device {
		t.Helper()

		d := phoneOf(user, name, at)
		require.NoError(t, devices.Create(ctx, d, 10, at.Add(-time.Hour), nil))

		return d
	}

	targetsOf := func(user domain.UserID) []domain.PushTarget {
		t.Helper()

		got, err := repo.PushTargets(ctx, user)
		require.NoError(t, err)

		return got
	}

	pixel, tab, quiet := device(alice.ID, "Pixel"), device(alice.ID, "Tab"), device(alice.ID, "Quiet")

	phone := domain.PushTarget{
		DeviceID: pixel.ID, UserID: alice.ID, Kind: domain.PushFCM, Address: "token-1",
		P256DH: bytes.Repeat([]byte{4}, 65), Auth: bytes.Repeat([]byte{1}, 16), CreatedAt: at, UpdatedAt: at,
	}
	tablet := domain.PushTarget{
		DeviceID: tab.ID, UserID: alice.ID, Kind: domain.PushUnifiedPush, Address: "https://ntfy.example/upAbc",
		P256DH: bytes.Repeat([]byte{4}, 65), Auth: bytes.Repeat([]byte{2}, 16), CreatedAt: at.Add(time.Minute), UpdatedAt: at.Add(time.Minute),
	}

	require.NoError(t, repo.SavePushTarget(ctx, phone))
	require.NoError(t, repo.SavePushTarget(ctx, tablet))

	got := targetsOf(alice.ID)
	require.Len(t, got, 2)
	assert.Equal(t, pixel.ID, got[0].DeviceID, "the oldest first")
	assert.Equal(t, phone.Auth, got[0].Auth, "the auth secret, opened")
	assert.Equal(t, domain.PushUnifiedPush, got[1].Kind)
	assert.Equal(t, tablet.Address, got[1].Address)

	var sealed []byte
	require.NoError(t, db.Pool.QueryRow(ctx, `SELECT auth_sealed FROM push_targets WHERE device_id = $1`, string(pixel.ID)).Scan(&sealed))
	assert.NotContains(t, string(sealed), string(phone.Auth), "sealed at rest")

	t.Run("the list of devices says how each takes alerts, and nothing of where", func(t *testing.T) {
		list, err := devices.ForUser(ctx, alice.ID)
		require.NoError(t, err)

		push := map[domain.DeviceID]domain.PushKind{}
		for _, d := range list {
			push[d.ID] = d.Push
		}

		assert.Equal(t, map[domain.DeviceID]domain.PushKind{
			pixel.ID: domain.PushFCM, tab.ID: domain.PushUnifiedPush, quiet.ID: "",
		}, push)
	})

	t.Run("a phone renews its token, and its target is replaced", func(t *testing.T) {
		renewed := phone
		renewed.Address, renewed.UpdatedAt = "token-2", at.Add(time.Hour)
		require.NoError(t, repo.SavePushTarget(ctx, renewed))

		got := targetsOf(alice.ID)
		require.Len(t, got, 2)
		assert.Equal(t, "token-2", got[0].Address)
		assert.True(t, got[0].CreatedAt.Equal(at), "made when it was first saved")
		assert.True(t, got[0].UpdatedAt.Equal(at.Add(time.Hour)))

		// The old token reported gone, after it was renewed, keeps the new one.
		require.NoError(t, repo.DeletePushTarget(ctx, pixel.ID, "token-1"))
		assert.Len(t, targetsOf(alice.ID), 2)

		switched := renewed
		switched.Kind, switched.Address = domain.PushUnifiedPush, "https://ntfy.example/upPixel"
		require.NoError(t, repo.SavePushTarget(ctx, switched))

		got = targetsOf(alice.ID)
		require.Len(t, got, 2, "still one for each phone")
		assert.Equal(t, domain.PushUnifiedPush, got[0].Kind)

		require.NoError(t, repo.SavePushTarget(ctx, renewed))
	})

	t.Run("only for a device of the user's", func(t *testing.T) {
		theirs := phone
		theirs.UserID, theirs.Address = bob.ID, "token-bob"
		require.ErrorIs(t, repo.SavePushTarget(ctx, theirs), domain.ErrNotFound, "alice's phone")
		assert.Empty(t, targetsOf(bob.ID))
		assert.Equal(t, "token-2", targetsOf(alice.ID)[0].Address, "untouched")

		none := phone
		none.DeviceID = domain.DeviceID(newID())
		require.ErrorIs(t, repo.SavePushTarget(ctx, none), domain.ErrNotFound, "no device")

		none.DeviceID = "not-a-uuid"
		require.ErrorIs(t, repo.SavePushTarget(ctx, none), domain.ErrNotFound)

		_, err := db.Pool.Exec(ctx, `INSERT INTO push_targets (device_id, user_id, kind, address, p256dh, auth_sealed, created_at, updated_at)
			VALUES ($1, $2, 'fcm', 'token-x', '\x04', '\x00', now(), now())`, newID(), string(alice.ID))
		require.Error(t, err, "the foreign key")
	})

	t.Run("a phone turns its alerts off", func(t *testing.T) {
		require.NoError(t, repo.RemovePushTarget(ctx, bob.ID, tab.ID), "not bob's")
		assert.Len(t, targetsOf(alice.ID), 2)

		require.NoError(t, repo.RemovePushTarget(ctx, alice.ID, tab.ID))
		require.NoError(t, repo.RemovePushTarget(ctx, alice.ID, tab.ID), "off already")
		require.NoError(t, repo.RemovePushTarget(ctx, alice.ID, "not-a-uuid"))

		got := targetsOf(alice.ID)
		require.Len(t, got, 1)
		assert.Equal(t, pixel.ID, got[0].DeviceID)
	})

	t.Run("a revoked phone's goes with it, and it takes no new one", func(t *testing.T) {
		require.NoError(t, repo.SavePushTarget(ctx, tablet))
		require.NoError(t, devices.Revoke(ctx, alice.ID, tab.ID, at.Add(2*time.Hour)))

		got := targetsOf(alice.ID)
		require.Len(t, got, 1)
		assert.Equal(t, pixel.ID, got[0].DeviceID)

		require.ErrorIs(t, repo.SavePushTarget(ctx, tablet), domain.ErrNotFound)
		assert.Len(t, targetsOf(alice.ID), 1)
	})

	t.Run("a revocation racing a save leaves no target", func(t *testing.T) {
		for range 20 {
			d := device(alice.ID, "Racing")
			target := phone
			target.DeviceID, target.Address = d.ID, "token-race"

			var (
				wg      sync.WaitGroup
				saveErr error
			)

			wg.Go(func() { saveErr = repo.SavePushTarget(ctx, target) })
			wg.Go(func() { assert.NoError(t, devices.Revoke(ctx, alice.ID, d.ID, at.Add(3*time.Hour))) })
			wg.Wait()

			if saveErr != nil {
				require.ErrorIs(t, saveErr, domain.ErrNotFound)
			}

			var n int
			require.NoError(t, db.Pool.QueryRow(ctx, `SELECT count(*) FROM push_targets WHERE device_id = $1`, string(d.ID)).Scan(&n))
			require.Zero(t, n, "the revoked phone takes no alerts")
		}
	})

	t.Run("signing every phone out drops every target", func(t *testing.T) {
		b1, b2 := device(bob.ID, "Bob's"), device(bob.ID, "Bob's other")

		for _, d := range []domain.Device{b1, b2} {
			target := phone
			target.DeviceID, target.UserID = d.ID, bob.ID
			require.NoError(t, repo.SavePushTarget(ctx, target))
		}

		require.Len(t, targetsOf(bob.ID), 2)

		ids, err := devices.RevokeAll(ctx, bob.ID, at.Add(4*time.Hour))
		require.NoError(t, err)
		assert.Len(t, ids, 2)
		assert.Empty(t, targetsOf(bob.ID))
		assert.Len(t, targetsOf(alice.ID), 1, "alice's kept")
	})

	t.Run("signing every phone out racing a save fails neither", func(t *testing.T) {
		for range 20 {
			target := phone
			target.DeviceID, target.UserID = device(bob.ID, "Racing").ID, bob.ID

			var (
				wg      sync.WaitGroup
				saveErr error
			)

			wg.Go(func() { saveErr = repo.SavePushTarget(ctx, target) })
			wg.Go(func() {
				_, err := devices.RevokeAll(ctx, bob.ID, at.Add(5*time.Hour))
				assert.NoError(t, err)
			})
			wg.Wait()

			if saveErr != nil {
				require.ErrorIs(t, saveErr, domain.ErrNotFound)
			}

			require.Empty(t, targetsOf(bob.ID), "no phone signed out takes alerts")
		}
	})

	t.Run("a device removed takes its target", func(t *testing.T) {
		_, err := db.Pool.Exec(ctx, `DELETE FROM devices WHERE id = $1`, string(pixel.ID))
		require.NoError(t, err)
		assert.Empty(t, targetsOf(alice.ID))
	})

	t.Run("they go with their user", func(t *testing.T) {
		last := device(alice.ID, "Last")
		target := phone
		target.DeviceID = last.ID
		require.NoError(t, repo.SavePushTarget(ctx, target))

		_, err := db.Pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, string(alice.ID))
		require.NoError(t, err)

		var n int
		require.NoError(t, db.Pool.QueryRow(ctx, `SELECT count(*) FROM push_targets`).Scan(&n))
		assert.Zero(t, n)
	})
}
