package notify_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/notify"
)

var (
	aliceUser    = domain.User{ID: "alice", Email: "alice@example.com"}
	onAlicePhone = auth.Principal{User: aliceUser, DeviceID: "phone", DeviceName: "Pixel 9"}
	atAliceDesk  = auth.Principal{User: aliceUser, SessionID: "s-1"}
)

// registered is a target as a phone gives it: what the service fills in left out.
func registered(t *testing.T, kind domain.PushKind, address string) domain.PushTarget {
	t.Helper()

	key, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)

	return domain.PushTarget{Kind: kind, Address: address, P256DH: key.PublicKey().Bytes(), Auth: bytes.Repeat([]byte{9}, 16)}
}

const longToken = "fGx1aB2cD3:APA91bHq_token-of-a-phone-0123456789"

func TestPushSetup(t *testing.T) {
	ctx := context.Background()

	s, d := newPhoneService(t)

	got, err := s.PushSetup(ctx, onAlicePhone, "phone")
	require.NoError(t, err)
	assert.Equal(t, notify.PushSetup{Enabled: true, PublicKey: "the-server-key"}, got)

	// Off by an admin: said, and the key still given.
	d.on.Store(false)

	got, err = s.PushSetup(ctx, onAlicePhone, "phone")
	require.NoError(t, err)
	assert.Equal(t, notify.PushSetup{PublicKey: "the-server-key"}, got)

	// The phone itself alone.
	for name, p := range map[string]auth.Principal{
		"at a browser":  atAliceDesk,
		"another phone": {User: aliceUser, DeviceID: "tablet"},
	} {
		_, err := s.PushSetup(ctx, p, "phone")
		require.ErrorIs(t, err, domain.ErrForbidden, name)
	}

	d.pusher.keyErr = errors.New("the key was not kept")
	_, err = s.PushSetup(ctx, onAlicePhone, "phone")
	require.ErrorIs(t, err, d.pusher.keyErr)
}

func TestRegisterPush(t *testing.T) {
	ctx := context.Background()

	t.Run("a phone registers its own, replacing what it had", func(t *testing.T) {
		s, d := newPhoneService(t)

		up := registered(t, domain.PushUnifiedPush, "https://ntfy.example/upNew")
		require.NoError(t, s.RegisterPush(ctx, onAlicePhone, "phone", up))

		got, err := d.targets.PushTargets(ctx, "alice")
		require.NoError(t, err)
		require.Len(t, got, 2, "the phone's replaced, the tablet's kept")

		mine := got[0]
		assert.Equal(t, domain.DeviceID("phone"), mine.DeviceID)
		assert.Equal(t, domain.UserID("alice"), mine.UserID)
		assert.Equal(t, domain.PushUnifiedPush, mine.Kind)
		assert.Equal(t, "https://ntfy.example/upNew", mine.Address)
		assert.Equal(t, up.P256DH, mine.P256DH)
		assert.True(t, mine.UpdatedAt.Equal(now), "noted when")
	})

	t.Run("kept while an admin has alerts to phones off", func(t *testing.T) {
		s, d := newPhoneService(t)
		d.on.Store(false)

		require.NoError(t, s.RegisterPush(ctx, onAlicePhone, "phone", registered(t, domain.PushFCM, longToken)))

		got, err := d.targets.PushTargets(ctx, "alice")
		require.NoError(t, err)
		assert.Equal(t, longToken, got[0].Address)
	})

	t.Run("only by the phone itself", func(t *testing.T) {
		s, d := newPhoneService(t)
		target := registered(t, domain.PushFCM, longToken)

		for name, p := range map[string]auth.Principal{
			"a browser":     atAliceDesk,
			"an API token":  {User: aliceUser, TokenID: "t-1"},
			"an agent":      {User: aliceUser, GrantID: "g-1"},
			"another phone": {User: aliceUser, DeviceID: "tablet"},
			"stepped up":    {User: aliceUser, DeviceID: "tablet", SteppedUp: true},
			"in Telegram":   {User: aliceUser},
		} {
			require.ErrorIs(t, s.RegisterPush(ctx, p, "phone", target), domain.ErrForbidden, name)
			require.ErrorIs(t, s.UnregisterPush(ctx, p, "phone"), domain.ErrForbidden, name)
		}

		assert.Equal(t, []string{"phone", "tablet"}, d.targets.left(), "untouched")
	})

	t.Run("what it gives is checked", func(t *testing.T) {
		s, d := newPhoneService(t)

		for name, target := range map[string]domain.PushTarget{
			"an endpoint in http": registered(t, domain.PushUnifiedPush, "http://ntfy.example/up"),
			"a token too short":   registered(t, domain.PushFCM, "tok-2"),
			"no key":              {Kind: domain.PushFCM, Address: longToken, Auth: bytes.Repeat([]byte{9}, 16)},
		} {
			require.ErrorIs(t, s.RegisterPush(ctx, onAlicePhone, "phone", target), domain.ErrInvalidInput, name)
		}

		got, err := d.targets.PushTargets(ctx, "alice")
		require.NoError(t, err)
		assert.Equal(t, "tok-1", got[0].Address, "the phone's as it was")
	})

	t.Run("a device another user's is not taken over", func(t *testing.T) {
		s, _ := newPhoneService(t)
		bob := auth.Principal{User: domain.User{ID: "bob"}, DeviceID: "phone"}

		require.ErrorIs(t, s.RegisterPush(ctx, bob, "phone", registered(t, domain.PushFCM, longToken)), domain.ErrNotFound)
	})

	t.Run("a phone turns its own off", func(t *testing.T) {
		s, d := newPhoneService(t)

		require.NoError(t, s.UnregisterPush(ctx, onAlicePhone, "phone"))
		require.NoError(t, s.UnregisterPush(ctx, onAlicePhone, "phone"), "off already")
		assert.Equal(t, []string{"tablet"}, d.targets.left())
	})

	t.Run("none on a server that sends phones nothing", func(t *testing.T) {
		s := notify.New(nil, nil, nil, "https://poly.example", logging.Noop())

		require.ErrorIs(t, s.RegisterPush(ctx, onAlicePhone, "phone", registered(t, domain.PushFCM, longToken)), domain.ErrNotFound)
		require.ErrorIs(t, s.UnregisterPush(ctx, onAlicePhone, "phone"), domain.ErrNotFound)
		require.ErrorIs(t, s.TestPush(ctx, atAliceDesk, "phone"), domain.ErrNotFound)
	})
}

func TestTestPush(t *testing.T) {
	ctx := context.Background()

	t.Run("at a browser to any phone, and from a phone to itself, at once", func(t *testing.T) {
		s, d := newPhoneService(t)

		require.NoError(t, s.TestPush(ctx, atAliceDesk, "tablet"))
		require.NoError(t, s.TestPush(ctx, onAlicePhone, "phone"))

		got := d.pusher.alerts("tablet")
		require.Len(t, got, 1, "sent before it answered")
		assert.Equal(t, "push_test", got[0].Kind)
		assert.Equal(t, "alice@example.com", got[0].Account)
		assert.Equal(t, "https://poly.example", got[0].Server)
		assert.Equal(t, "Test alert", got[0].Title)
		assert.NotEmpty(t, got[0].ID)
		assert.Len(t, d.pusher.alerts("phone"), 1)
	})

	t.Run("who may", func(t *testing.T) {
		s, d := newPhoneService(t)

		for name, p := range map[string]auth.Principal{
			"another phone": onAlicePhone,
			"an API token":  {User: aliceUser, TokenID: "t-1"},
			"an agent":      {User: aliceUser, GrantID: "g-1"},
			"in Telegram":   {User: aliceUser},
		} {
			require.ErrorIs(t, s.TestPush(ctx, p, "tablet"), domain.ErrForbidden, name)
		}

		assert.Zero(t, d.pusher.tries.Load())
	})

	t.Run("only to a phone of the user's that takes alerts", func(t *testing.T) {
		s, d := newPhoneService(t)
		bob := auth.Principal{User: domain.User{ID: "bob"}, SessionID: "s-2"}

		require.ErrorIs(t, s.TestPush(ctx, bob, "tablet"), domain.ErrNotFound, "alice's")
		require.ErrorIs(t, s.TestPush(ctx, atAliceDesk, "watch"), domain.ErrNotFound, "takes none")
		assert.Zero(t, d.pusher.tries.Load())
	})

	t.Run("not while an admin has alerts to phones off", func(t *testing.T) {
		s, d := newPhoneService(t)
		d.on.Store(false)

		require.ErrorIs(t, s.TestPush(ctx, atAliceDesk, "tablet"), domain.ErrPushOff)
		assert.Zero(t, d.pusher.tries.Load())
	})

	t.Run("a few to each phone", func(t *testing.T) {
		s, d := newPhoneService(t)

		require.NoError(t, s.TestPush(ctx, atAliceDesk, "tablet"))
		require.NoError(t, s.TestPush(ctx, onAlicePhone, "phone"))
		require.NoError(t, s.TestPush(ctx, atAliceDesk, "tablet"))
		require.ErrorIs(t, s.TestPush(ctx, atAliceDesk, "tablet"), domain.ErrRateLimited)
		require.NoError(t, s.TestPush(ctx, atAliceDesk, "phone"), "its own")

		assert.Len(t, d.pusher.alerts("tablet"), 2)
	})

	t.Run("says why it did not go, and drops a phone gone", func(t *testing.T) {
		s, d := newPhoneService(t)
		d.pusher.failWith("tablet", &domain.PushLater{Err: errors.New("the endpoint at ntfy.example answered 503")},
			errors.New("the endpoint at ntfy.example answered 400"), domain.ErrPushGone)

		err := s.TestPush(ctx, atAliceDesk, "tablet")
		require.ErrorIs(t, err, domain.ErrPushFailed)
		assert.Contains(t, err.Error(), "try again in a while")
		assert.Contains(t, err.Error(), "answered 503")
		assert.NotErrorIs(t, err, context.Canceled)

		d.tests.used = map[string]int{}

		err = s.TestPush(ctx, atAliceDesk, "tablet")
		require.ErrorIs(t, err, domain.ErrPushFailed)
		assert.Contains(t, err.Error(), "answered 400")
		assert.Equal(t, []string{"phone", "tablet"}, d.targets.left(), "kept, not gone")

		err = s.TestPush(ctx, atAliceDesk, "tablet")
		require.ErrorIs(t, err, domain.ErrPushFailed)
		assert.Contains(t, err.Error(), "registers again")
		assert.Equal(t, []string{"phone"}, d.targets.left(), "gone, so dropped")
		assert.Empty(t, d.pusher.alerts("tablet"))
	})

	t.Run("never tried again", func(t *testing.T) {
		s, d := newPhoneService(t)
		d.pusher.failWith("tablet", &domain.PushLater{Err: errors.New("busy")})

		require.ErrorIs(t, s.TestPush(ctx, atAliceDesk, "tablet"), domain.ErrPushFailed)

		time.Sleep(20 * time.Millisecond) // a retry would come after a millisecond
		assert.Equal(t, int32(1), d.pusher.tries.Load())
	})
}
