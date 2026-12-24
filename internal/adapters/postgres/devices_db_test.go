//go:build db

package postgres_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

func hashOf(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}

func phoneOf(user domain.UserID, name string, at time.Time) domain.Device {
	return domain.Device{
		ID: domain.DeviceID(newID()), UserID: user, Name: name, Platform: domain.PlatformAndroid, SigningKey: "KEY",
		CreatedAt: at, LastSeenAt: at, RefreshedAt: at,
	}
}

func phoneTokens(d domain.Device, access, refresh string, at time.Time) []ports.HashedDeviceToken {
	return []ports.HashedDeviceToken{
		{Hash: hashOf(access), Token: domain.DeviceToken{DeviceID: d.ID, Kind: domain.DeviceAccess, CreatedAt: at, ExpiresAt: at.Add(time.Hour)}},
		{Hash: hashOf(refresh), Token: domain.DeviceToken{DeviceID: d.ID, Kind: domain.DeviceRefresh, CreatedAt: at, ExpiresAt: at.Add(30 * 24 * time.Hour)}},
	}
}

func TestDevices(t *testing.T) {
	ctx := context.Background()
	db := fresh(t)
	repo := postgres.NewDevices(db)
	alice := seedUser(t, db, "alice@x.io", domain.RoleUser)
	bob := seedUser(t, db, "bob@x.io", domain.RoleUser)

	idle := at.Add(-30 * 24 * time.Hour)

	pixel := phoneOf(alice.ID, "Pixel 9", at)
	require.NoError(t, repo.Create(ctx, pixel, 2, idle, phoneTokens(pixel, "pd_a", "pdr_a", at)))

	got, err := repo.Get(ctx, pixel.ID)
	require.NoError(t, err)
	assert.Equal(t, pixel, got)

	_, err = repo.Get(ctx, "not-a-uuid")
	require.ErrorIs(t, err, domain.ErrNotFound)

	t.Run("at most so many signed in a user, those idle past the window not counted", func(t *testing.T) {
		old := phoneOf(alice.ID, "Old", idle.Add(-time.Hour))
		require.NoError(t, repo.Create(ctx, old, 3, idle.Add(-2*time.Hour), nil))

		second := phoneOf(alice.ID, "Second", at.Add(time.Minute))
		require.NoError(t, repo.Create(ctx, second, 2, idle, nil), "the old one is idle")

		third := phoneOf(alice.ID, "Third", at.Add(2*time.Minute))
		require.ErrorIs(t, repo.Create(ctx, third, 2, idle, nil), domain.ErrDeviceLimit)

		_, err := repo.Get(ctx, third.ID)
		require.ErrorIs(t, err, domain.ErrNotFound, "nothing kept")

		require.NoError(t, repo.Create(ctx, phoneOf(bob.ID, "Bob's", at), 2, idle, nil), "per user")
	})

	t.Run("racing sign-ins cannot both take the last place", func(t *testing.T) {
		carol := seedUser(t, db, "carol@x.io", domain.RoleUser)

		var (
			wg      sync.WaitGroup
			mu      sync.Mutex
			refused int
		)

		for i := range 6 {
			wg.Add(1)

			go func() {
				defer wg.Done()

				err := repo.Create(ctx, phoneOf(carol.ID, "Racer", at.Add(time.Duration(i)*time.Second)), 3, idle, nil)
				if err != nil {
					assert.ErrorIs(t, err, domain.ErrDeviceLimit)
					mu.Lock()
					refused++
					mu.Unlock()
				}
			}()
		}

		wg.Wait()
		assert.Equal(t, 3, refused)

		list, err := repo.ForUser(ctx, carol.ID)
		require.NoError(t, err)
		assert.Len(t, list, 3)
	})

	t.Run("tokens by their hashes; a refresh token taken once", func(t *testing.T) {
		access, err := repo.Access(ctx, hashOf("pd_a"), at)
		require.NoError(t, err)
		assert.Equal(t, domain.DeviceToken{DeviceID: pixel.ID, Kind: domain.DeviceAccess, CreatedAt: at, ExpiresAt: at.Add(time.Hour), UsedAt: at}, access)

		_, err = repo.Access(ctx, hashOf("pdr_a"), at)
		require.ErrorIs(t, err, domain.ErrNotFound, "a refresh token is no access token")

		first, err := repo.TakeRefresh(ctx, hashOf("pdr_a"), at.Add(time.Minute))
		require.NoError(t, err)
		assert.True(t, first.UsedAt.IsZero(), "unused until now")

		again, err := repo.TakeRefresh(ctx, hashOf("pdr_a"), at.Add(2*time.Minute))
		require.NoError(t, err)
		assert.Equal(t, at.Add(time.Minute), again.UsedAt, "used: a copy is about")

		_, err = repo.TakeRefresh(ctx, hashOf("pd_a"), at)
		require.ErrorIs(t, err, domain.ErrNotFound, "an access token is no refresh token")

		later := at.Add(time.Hour)
		require.NoError(t, repo.Rotate(ctx, pixel.ID, later, phoneTokens(pixel, "pd_b", "pdr_b", later)))

		got, err := repo.Get(ctx, pixel.ID)
		require.NoError(t, err)
		assert.Equal(t, later, got.RefreshedAt)
		assert.Equal(t, later, got.LastSeenAt)

		_, err = repo.Access(ctx, hashOf("pd_b"), at)
		require.NoError(t, err)

		require.NoError(t, repo.Touch(ctx, pixel.ID, later.Add(time.Minute)))
		got, err = repo.Get(ctx, pixel.ID)
		require.NoError(t, err)
		assert.Equal(t, later.Add(time.Minute), got.LastSeenAt)
	})

	t.Run("a refresh token taken in a transaction that fails is not used", func(t *testing.T) {
		gina := seedUser(t, db, "gina@x.io", domain.RoleUser)
		g := phoneOf(gina.ID, "G", at)
		require.NoError(t, repo.Create(ctx, g, 5, idle, phoneTokens(g, "pd_g", "pdr_g", at)))

		failed := errors.New("rotation failed")

		err := db.WithinTx(ctx, func(ctx context.Context) error {
			took, err := repo.TakeRefresh(ctx, hashOf("pdr_g"), at)
			require.NoError(t, err)
			assert.True(t, took.UsedAt.IsZero())

			return failed
		})
		require.ErrorIs(t, err, failed)

		again, err := repo.TakeRefresh(ctx, hashOf("pdr_g"), at.Add(time.Minute))
		require.NoError(t, err)
		assert.True(t, again.UsedAt.IsZero(), "the failed take was undone")
	})

	t.Run("a used refresh token is answered again while nobody used what it gave", func(t *testing.T) {
		rita := seedUser(t, db, "rita@x.io", domain.RoleUser)
		r := phoneOf(rita.ID, "R", at)
		require.NoError(t, repo.Create(ctx, r, 5, idle, phoneTokens(r, "pd_r", "pdr_r", at)))

		given := func(access, refresh string) {
			t.Helper()

			tokens := phoneTokens(r, access, refresh, at)
			for i := range tokens {
				tokens[i].Token.Parent = hashOf("pdr_r")
			}

			require.NoError(t, repo.Rotate(ctx, r.ID, at, tokens))
		}

		repeat := func() bool {
			t.Helper()

			ok, err := repo.Repeat(ctx, hashOf("pdr_r"))
			require.NoError(t, err)

			return ok
		}

		_, err := repo.TakeRefresh(ctx, hashOf("pdr_r"), at)
		require.NoError(t, err)
		assert.False(t, repeat(), "it gave nothing yet")

		given("pd_r1", "pdr_r1")

		_, err = repo.Access(ctx, hashOf("pd_r"), at)
		require.NoError(t, err)
		assert.True(t, repeat(), "the access token from before is not one it gave")

		_, err = repo.Access(ctx, hashOf("pd_r1"), at)
		require.ErrorIs(t, err, domain.ErrNotFound, "dropped")

		replaced, err := repo.TakeRefresh(ctx, hashOf("pdr_r1"), at)
		require.NoError(t, err)
		assert.True(t, replaced.Superseded)
		assert.Equal(t, hashOf("pdr_r"), replaced.Parent)
		assert.False(t, repeat(), "the one replaced was shown")

		_, err = db.Pool.Exec(ctx, `DELETE FROM device_tokens WHERE hash = $1`, hashOf("pdr_r1"))
		require.NoError(t, err)
		given("pd_r2", "pdr_r2")

		used, err := repo.Access(ctx, hashOf("pd_r2"), at.Add(time.Second))
		require.NoError(t, err)
		assert.Equal(t, at.Add(time.Second), used.UsedAt)
		assert.False(t, repeat(), "its access token was used")

		used, err = repo.Access(ctx, hashOf("pd_r2"), at.Add(time.Minute))
		require.NoError(t, err)
		assert.Equal(t, at.Add(time.Second), used.UsedAt, "its first use")
	})

	t.Run("an access token first used as its refresh token is sent again: one of the two wins", func(t *testing.T) {
		sam := seedUser(t, db, "sam@x.io", domain.RoleUser)

		for n := range 20 {
			d := phoneOf(sam.ID, "S", at)
			first, access, refresh := fmt.Sprint("pdr_s", n), fmt.Sprint("pd_t", n), fmt.Sprint("pdr_t", n)
			require.NoError(t, repo.Create(ctx, d, 100, idle, phoneTokens(d, fmt.Sprint("pd_s", n), first, at)))

			tokens := phoneTokens(d, access, refresh, at)
			for i := range tokens {
				tokens[i].Token.Parent = hashOf(first)
			}

			require.NoError(t, repo.Rotate(ctx, d.ID, at, tokens))

			var (
				wg                  sync.WaitGroup
				repeated            bool
				repeatErr, usingErr error
			)

			wg.Go(func() { repeated, repeatErr = repo.Repeat(ctx, hashOf(first)) })
			wg.Go(func() { _, usingErr = repo.Access(ctx, hashOf(access), at) })
			wg.Wait()

			require.NoError(t, repeatErr)

			if repeated {
				require.ErrorIs(t, usingErr, domain.ErrNotFound)
			} else {
				require.NoError(t, usingErr)
			}
		}
	})

	t.Run("a refresh in a transaction and a revocation wait for each other in turn", func(t *testing.T) {
		hal := seedUser(t, db, "hal@x.io", domain.RoleUser)
		h := phoneOf(hal.ID, "H", at)
		require.NoError(t, repo.Create(ctx, h, 5, idle, phoneTokens(h, "pd_h", "pdr_h", at)))

		revoked := make(chan error, 1)

		err := db.WithinTx(ctx, func(ctx context.Context) error {
			if _, err := repo.TakeRefresh(ctx, hashOf("pdr_h"), at); err != nil {
				return err
			}

			go func() { revoked <- repo.Revoke(context.Background(), hal.ID, h.ID, at) }()

			time.Sleep(300 * time.Millisecond) // the revocation waits for the device's row

			return repo.Rotate(ctx, h.ID, at, phoneTokens(h, "pd_h2", "pdr_h2", at))
		})
		require.NoError(t, err, "no deadlock")
		require.NoError(t, <-revoked)

		_, err = repo.Access(ctx, hashOf("pd_h2"), at)
		require.ErrorIs(t, err, domain.ErrNotFound, "revoked after the rotation: its tokens gone too")
	})

	t.Run("nonces, once, its phone's alone, for a while", func(t *testing.T) {
		other := phoneOf(bob.ID, "Other", at)
		require.NoError(t, repo.Create(ctx, other, 5, idle, nil))

		require.NoError(t, repo.SaveNonce(ctx, pixel.ID, hashOf("n-1"), at.Add(time.Minute)))
		require.ErrorIs(t, repo.TakeNonce(ctx, other.ID, hashOf("n-1"), at), domain.ErrNotFound, "another phone's")
		require.NoError(t, repo.TakeNonce(ctx, pixel.ID, hashOf("n-1"), at))
		require.ErrorIs(t, repo.TakeNonce(ctx, pixel.ID, hashOf("n-1"), at), domain.ErrNotFound, "once")

		require.NoError(t, repo.SaveNonce(ctx, pixel.ID, hashOf("n-2"), at.Add(time.Minute)))
		require.ErrorIs(t, repo.TakeNonce(ctx, pixel.ID, hashOf("n-2"), at.Add(time.Minute)), domain.ErrNotFound, "expired")
	})

	t.Run("pairing codes, once, a user's last alone", func(t *testing.T) {
		require.NoError(t, repo.SavePairing(ctx, alice.ID, hashOf("CODE1"), at.Add(10*time.Minute)))
		require.NoError(t, repo.SavePairing(ctx, alice.ID, hashOf("CODE2"), at.Add(10*time.Minute)))

		_, err := repo.TakePairing(ctx, hashOf("CODE1"), at)
		require.ErrorIs(t, err, domain.ErrNotFound, "replaced")

		user, err := repo.TakePairing(ctx, hashOf("CODE2"), at)
		require.NoError(t, err)
		assert.Equal(t, alice.ID, user)

		_, err = repo.TakePairing(ctx, hashOf("CODE2"), at)
		require.ErrorIs(t, err, domain.ErrNotFound, "once")

		require.NoError(t, repo.SavePairing(ctx, bob.ID, hashOf("CODE3"), at.Add(10*time.Minute)))
		_, err = repo.TakePairing(ctx, hashOf("CODE3"), at.Add(10*time.Minute))
		require.ErrorIs(t, err, domain.ErrNotFound, "expired")
	})

	t.Run("revoked: listed no more, its tokens and nonces gone at once", func(t *testing.T) {
		require.NoError(t, repo.SaveNonce(ctx, pixel.ID, hashOf("n-3"), at.Add(time.Minute)))

		require.ErrorIs(t, repo.Revoke(ctx, bob.ID, pixel.ID, at), domain.ErrNotFound, "never another user's")
		require.NoError(t, repo.Revoke(ctx, alice.ID, pixel.ID, at.Add(2*time.Hour)))
		require.ErrorIs(t, repo.Revoke(ctx, alice.ID, pixel.ID, at.Add(3*time.Hour)), domain.ErrNotFound, "once")

		got, err := repo.Get(ctx, pixel.ID)
		require.NoError(t, err)
		assert.Equal(t, at.Add(2*time.Hour), got.RevokedAt)

		_, err = repo.Access(ctx, hashOf("pd_b"), at)
		require.ErrorIs(t, err, domain.ErrNotFound)
		_, err = repo.TakeRefresh(ctx, hashOf("pdr_b"), at)
		require.ErrorIs(t, err, domain.ErrNotFound)
		require.ErrorIs(t, repo.TakeNonce(ctx, pixel.ID, hashOf("n-3"), at), domain.ErrNotFound)

		require.ErrorIs(t, repo.Rotate(ctx, pixel.ID, at, phoneTokens(pixel, "pd_c", "pdr_c", at)), domain.ErrNotFound, "no tokens for a revoked phone")

		list, err := repo.ForUser(ctx, alice.ID)
		require.NoError(t, err)

		for _, d := range list {
			assert.NotEqual(t, pixel.ID, d.ID)
		}

		assert.Equal(t, "Second", list[0].Name, "the newest first")
	})

	t.Run("all a user's at once", func(t *testing.T) {
		dave := seedUser(t, db, "dave@x.io", domain.RoleUser)
		a, b := phoneOf(dave.ID, "A", at), phoneOf(dave.ID, "B", at)
		require.NoError(t, repo.Create(ctx, a, 5, idle, phoneTokens(a, "pd_da", "pdr_da", at)))
		require.NoError(t, repo.Create(ctx, b, 5, idle, phoneTokens(b, "pd_db", "pdr_db", at)))

		ids, err := repo.RevokeAll(ctx, dave.ID, at)
		require.NoError(t, err)
		assert.ElementsMatch(t, []domain.DeviceID{a.ID, b.ID}, ids)

		_, err = repo.Access(ctx, hashOf("pd_da"), at)
		require.ErrorIs(t, err, domain.ErrNotFound)

		ids, err = repo.RevokeAll(ctx, dave.ID, at)
		require.NoError(t, err)
		assert.Empty(t, ids)
	})

	t.Run("all a user's drops their pairing code too, with no phone signed in", func(t *testing.T) {
		erin := seedUser(t, db, "erin@x.io", domain.RoleUser)
		require.NoError(t, repo.SavePairing(ctx, erin.ID, hashOf("ERIN"), at.Add(10*time.Minute)))
		require.NoError(t, repo.SavePairing(ctx, bob.ID, hashOf("BOB"), at.Add(10*time.Minute)))

		ids, err := repo.RevokeAll(ctx, erin.ID, at)
		require.NoError(t, err)
		assert.Empty(t, ids)

		_, err = repo.TakePairing(ctx, hashOf("ERIN"), at)
		require.ErrorIs(t, err, domain.ErrNotFound, "a code made before signs no phone in after")

		user, err := repo.TakePairing(ctx, hashOf("BOB"), at)
		require.NoError(t, err, "another user's stays")
		assert.Equal(t, bob.ID, user)
	})

	t.Run("all a user's waits for a sign-in under way, and revokes it too", func(t *testing.T) {
		fay := seedUser(t, db, "fay@x.io", domain.RoleUser)
		late := phoneOf(fay.ID, "Late", at)

		type revoked struct {
			ids []domain.DeviceID
			err error
		}

		done := make(chan revoked, 1)

		err := db.WithinTx(ctx, func(ctx context.Context) error {
			if err := repo.Create(ctx, late, 5, idle, phoneTokens(late, "pd_late", "pdr_late", at)); err != nil {
				return err
			}

			go func() {
				ids, err := repo.RevokeAll(context.Background(), fay.ID, at)
				done <- revoked{ids, err}
			}()

			// It waits for the sign-in's transaction, the user's row locked.
			time.Sleep(300 * time.Millisecond)

			return nil
		})
		require.NoError(t, err)

		got := <-done
		require.NoError(t, got.err)
		assert.Equal(t, []domain.DeviceID{late.ID}, got.ids, "the sign-in that was under way is revoked too")

		_, err = repo.Access(ctx, hashOf("pd_late"), at)
		require.ErrorIs(t, err, domain.ErrNotFound)
	})

	t.Run("pruned once ended", func(t *testing.T) {
		n, err := repo.Prune(ctx, at.Add(48*time.Hour), at.Add(3*time.Hour))
		require.NoError(t, err)
		assert.Positive(t, n)

		_, err = repo.Get(ctx, pixel.ID)
		require.ErrorIs(t, err, domain.ErrNotFound, "revoked before before: gone")

		_, err = repo.TakeRefresh(ctx, hashOf("pdr_b"), at)
		require.ErrorIs(t, err, domain.ErrNotFound)
	})

	t.Run("a refresh token used long ago pruned, a recent one kept to tell a copy", func(t *testing.T) {
		ivy := seedUser(t, db, "ivy@x.io", domain.RoleUser)
		start := at.Add(10 * time.Hour)
		i := phoneOf(ivy.ID, "I", start)
		require.NoError(t, repo.Create(ctx, i, 5, idle, phoneTokens(i, "pd_i1", "pdr_i1", start)))

		refresh := func(old, next string, when time.Time) {
			t.Helper()

			_, err := repo.TakeRefresh(ctx, hashOf(old), when)
			require.NoError(t, err)
			require.NoError(t, repo.Rotate(ctx, i.ID, when, phoneTokens(i, "pd_"+next, "pdr_"+next, when)))
		}

		refresh("pdr_i1", "i2", start.Add(time.Hour))
		refresh("pdr_i2", "i3", start.Add(3*time.Hour))

		_, err := repo.Prune(ctx, start, start.Add(2*time.Hour))
		require.NoError(t, err)

		_, err = repo.TakeRefresh(ctx, hashOf("pdr_i1"), start.Add(4*time.Hour))
		require.ErrorIs(t, err, domain.ErrNotFound, "used before before")

		kept, err := repo.TakeRefresh(ctx, hashOf("pdr_i2"), start.Add(4*time.Hour))
		require.NoError(t, err)
		assert.Equal(t, start.Add(3*time.Hour), kept.UsedAt, "used since: kept, to tell a copy")

		_, err = repo.Get(ctx, i.ID)
		require.NoError(t, err, "the phone refreshed since: kept")
	})
}

// A held action decided on a phone keeps where it was decided.
func TestConfirmationDecidedOnPhone(t *testing.T) {
	ctx := context.Background()
	db := fresh(t)
	repo := postgres.NewConfirmations(db)
	u := seedUser(t, db, "a@x.io", domain.RoleUser)

	c := domain.Confirmation{
		ID: domain.ConfirmationID(newID()), OwnerID: u.ID, Kind: domain.ConfirmKillOff, TokenID: "t-1", Agent: "deploy",
		What: "Turn your kill switch off", Payload: []byte(`{}`), Status: domain.ConfirmPending, CreatedAt: at, ExpiresAt: at.Add(time.Hour),
	}
	require.NoError(t, repo.Create(ctx, c))

	decided, err := repo.Decide(ctx, u.ID, c.ID, domain.ConfirmConfirmed, at.Add(time.Minute), domain.ConfirmViaPhone)
	require.NoError(t, err)
	assert.Equal(t, domain.ConfirmViaPhone, decided.DecidedVia)

	got, err := repo.Get(ctx, u.ID, c.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.ConfirmViaPhone, got.DecidedVia)
}
