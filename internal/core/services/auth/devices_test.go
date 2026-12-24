package auth_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
)

// phoneKey is a software P-256 key, as a phone's keystore would hold.
type phoneKey struct {
	priv *ecdsa.PrivateKey
}

func newPhoneKey(t *testing.T) phoneKey {
	t.Helper()

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	return phoneKey{priv: priv}
}

// public is the key as the app registers it: SPKI DER, standard base64.
func (k phoneKey) public(t *testing.T) string {
	t.Helper()

	der, err := x509.MarshalPKIXPublicKey(&k.priv.PublicKey)
	require.NoError(t, err)

	return base64.StdEncoding.EncodeToString(der)
}

// origin is the server's the phones in these tests sign in to.
const origin = "https://app.example"

// sign signs a request's canonical form as the app does: SHA256withECDSA, DER, base64.
func (k phoneKey) sign(t *testing.T, method, path string, body []byte, nonce string) string {
	t.Helper()

	return k.signFor(t, origin, method, path, body, nonce)
}

// signFor signs a request for the server at origin.
func (k phoneKey) signFor(t *testing.T, origin, method, path string, body []byte, nonce string) string {
	t.Helper()

	digest := sha256.Sum256([]byte(auth.StepUpMessage(origin, method, path, body, nonce)))
	sig, err := ecdsa.SignASN1(rand.Reader, k.priv, digest[:])
	require.NoError(t, err)

	return base64.StdEncoding.EncodeToString(sig)
}

// clockAt is a clock tests move.
type clockAt struct {
	mu sync.Mutex
	at time.Time
}

func (c *clockAt) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.at
}

func (c *clockAt) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.at = c.at.Add(d)
}

// told keeps the phones its user was told of, and those signed out.
type told struct {
	mu      sync.Mutex
	devices []domain.Device
	ended   []domain.DeviceID
}

func (n *told) DeviceSignedIn(_ domain.UserID, d domain.Device) {
	n.mu.Lock()
	defer n.mu.Unlock()

	n.devices = append(n.devices, d)
}

func (n *told) end(_ context.Context, id domain.DeviceID) {
	n.mu.Lock()
	defer n.mu.Unlock()

	n.ended = append(n.ended, id)
}

type phones struct {
	d     deps
	svc   *auth.Service
	repo  *fakeDevices
	clock *clockAt
	told  *told
	user  domain.User
	key   phoneKey
	cfg   *auth.Config // read on every use, as the settings are
}

func newPhones(t *testing.T, cfg func(*auth.Config), extra ...auth.Option) phones {
	t.Helper()

	return newPhonesWith(t, newDeps(t), cfg, extra...)
}

func newPhonesWith(t *testing.T, d deps, cfg func(*auth.Config), extra ...auth.Option) phones {
	t.Helper()

	d.allow(true)

	c := auth.DefaultConfig()
	if cfg != nil {
		cfg(&c)
	}

	p := phones{
		d: d, repo: newFakeDevices(), clock: &clockAt{at: now}, told: &told{}, user: user("u1", domain.RoleUser), key: newPhoneKey(t),
		cfg: &c,
	}

	d.hasher.EXPECT().Hash("polythought-dummy-password").Return(dummyHash, nil).Once()
	d.users.EXPECT().ByID(mock.Anything, p.user.ID).Return(p.user, nil).Maybe()

	svc, err := auth.New(c, auth.Repositories{
		Users: d.users, Sessions: d.sessions, Tokens: d.tokens, Invites: d.invites, EmailTokens: d.links, Tx: fakeTx{p.repo},
		JoinRequests: d.joins, Devices: p.repo,
	}, d.hasher, d.limiter, logging.Noop(), append([]auth.Option{
		auth.WithClock(p.clock.now), auth.WithLater(func(f func()) { f() }),
		auth.WithLiveConfig(func() auth.Config { return *p.cfg }),
		auth.WithDeviceNotifier(p.told), auth.WithDeviceEnded(p.told.end), auth.WithStepUpOrigin(origin),
	}, extra...)...)
	require.NoError(t, err)

	p.svc = svc

	return p
}

func (p phones) input(t *testing.T) auth.DeviceInput {
	t.Helper()

	return auth.DeviceInput{Name: "  Pixel 9 ", Platform: domain.PlatformAndroid, SigningKey: p.key.public(t), IP: "1.2.3.4"}
}

// login signs a phone in by password.
func (p phones) login(t *testing.T) auth.DeviceTokens {
	t.Helper()

	p.d.users.EXPECT().ByEmail(mock.Anything, "u1@example.com").Return(p.user, userHash, nil).Once()
	p.d.hasher.EXPECT().Verify(goodPass, userHash).Return(true, false, nil).Once()

	out, err := p.svc.DeviceLogin(context.Background(), auth.DeviceLoginInput{DeviceInput: p.input(t), Email: "U1@example.com", Password: goodPass})
	require.NoError(t, err)

	return out
}

func TestDeviceLogin(t *testing.T) {
	ctx := context.Background()

	t.Run("signs a phone in with tokens of its own, and tells the user", func(t *testing.T) {
		p := newPhones(t, nil)
		out := p.login(t)

		assert.True(t, strings.HasPrefix(out.Access, "pd_"), out.Access)
		assert.True(t, strings.HasPrefix(out.Refresh, "pdr_"), out.Refresh)
		assert.Equal(t, time.Hour, out.ExpiresIn)
		assert.Equal(t, "Pixel 9", out.Device.Name, "trimmed")
		assert.Equal(t, p.user.ID, out.Device.UserID)
		assert.Equal(t, now, out.Device.RefreshedAt)

		require.Len(t, p.told.devices, 1)
		assert.Equal(t, out.Device.ID, p.told.devices[0].ID)

		for h := range p.repo.tokens {
			assert.Len(t, h, 32, "tokens are kept as their hashes")
		}

		principal, err := p.svc.AuthenticateDevice(ctx, out.Access)
		require.NoError(t, err)
		assert.Equal(t, out.Device.ID, principal.DeviceID)
		assert.Equal(t, "Pixel 9", principal.DeviceName)
		assert.True(t, principal.FromPhone())
		assert.False(t, principal.Itself(), "a phone is not the user at a browser")
		assert.False(t, principal.ViaSession())

		_, err = p.svc.AuthenticateDevice(ctx, out.Refresh)
		require.ErrorIs(t, err, domain.ErrUnauthenticated, "a refresh token is no access token")

		_, err = p.svc.AuthenticateToken(ctx, out.Access)
		require.ErrorIs(t, err, domain.ErrUnauthenticated, "nor an API token")
	})

	t.Run("by the browser's rules", func(t *testing.T) {
		disabled, unverified := user("u1", domain.RoleUser), user("u1", domain.RoleUser)
		disabled.DisabledAt = now
		unverified.EmailVerifiedAt = time.Time{}

		for name, tt := range map[string]struct {
			user domain.User
			ok   bool
			want error
		}{
			"a wrong password":   {user("u1", domain.RoleUser), false, domain.ErrInvalidCredentials},
			"a disabled account": {disabled, true, domain.ErrUserDisabled},
			"an unverified one":  {unverified, true, domain.ErrEmailNotVerified},
		} {
			t.Run(name, func(t *testing.T) {
				p := newPhones(t, nil)
				p.d.users.EXPECT().ByEmail(mock.Anything, "u1@example.com").Return(tt.user, userHash, nil).Once()
				p.d.hasher.EXPECT().Verify(goodPass, userHash).Return(tt.ok, false, nil).Once()

				in := p.input(t)

				_, err := p.svc.DeviceLogin(ctx, auth.DeviceLoginInput{DeviceInput: in, Email: "u1@example.com", Password: goodPass})
				require.ErrorIs(t, err, tt.want)
				assert.Zero(t, p.repo.count())
			})
		}
	})

	t.Run("and its limits", func(t *testing.T) {
		d := newDeps(t)
		d.limiter.EXPECT().Allow("login:ip:1.2.3.4").Return(false).Once()

		repo := newFakeDevices()
		d.hasher.EXPECT().Hash(mock.Anything).Return(dummyHash, nil).Once()
		svc, err := auth.New(auth.DefaultConfig(), auth.Repositories{Users: d.users, Devices: repo, Tx: d.tx}, d.hasher, d.limiter, logging.Noop())
		require.NoError(t, err)

		in := auth.DeviceInput{Name: "Pixel", Platform: domain.PlatformAndroid, SigningKey: newPhoneKey(t).public(t), IP: "1.2.3.4"}
		_, err = svc.DeviceLogin(ctx, auth.DeviceLoginInput{DeviceInput: in, Email: "u1@example.com", Password: goodPass})
		require.ErrorIs(t, err, domain.ErrRateLimited)
	})

	t.Run("what the phone says of itself is checked", func(t *testing.T) {
		rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
		require.NoError(t, err)
		rsaDER, err := x509.MarshalPKIXPublicKey(&rsaKey.PublicKey)
		require.NoError(t, err)

		p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
		require.NoError(t, err)
		p384DER, err := x509.MarshalPKIXPublicKey(&p384.PublicKey)
		require.NoError(t, err)

		good := newPhoneKey(t).public(t)

		for name, in := range map[string]auth.DeviceInput{
			"no name":          {Name: " ", Platform: domain.PlatformAndroid, SigningKey: good},
			"a name too long":  {Name: strings.Repeat("x", 65), Platform: domain.PlatformAndroid, SigningKey: good},
			"a control in it":  {Name: "Pixel\n9", Platform: domain.PlatformAndroid, SigningKey: good},
			"another platform": {Name: "Pixel", Platform: "windows", SigningKey: good},
			"no key":           {Name: "Pixel", Platform: domain.PlatformAndroid},
			"not base64":       {Name: "Pixel", Platform: domain.PlatformAndroid, SigningKey: "!!"},
			"an RSA key":       {Name: "Pixel", Platform: domain.PlatformAndroid, SigningKey: base64.StdEncoding.EncodeToString(rsaDER)},
			"another curve":    {Name: "Pixel", Platform: domain.PlatformAndroid, SigningKey: base64.StdEncoding.EncodeToString(p384DER)},
		} {
			t.Run(name, func(t *testing.T) {
				p := newPhones(t, nil)

				_, err := p.svc.DeviceLogin(ctx, auth.DeviceLoginInput{DeviceInput: in, Email: "u1@example.com", Password: goodPass})
				require.ErrorIs(t, err, domain.ErrInvalidInput)
			})
		}
	})
}

func TestDeviceLimit(t *testing.T) {
	p := newPhones(t, func(c *auth.Config) { c.MaxDevices = 2 })

	p.login(t)
	p.login(t)

	p.d.users.EXPECT().ByEmail(mock.Anything, "u1@example.com").Return(p.user, userHash, nil).Once()
	p.d.hasher.EXPECT().Verify(goodPass, userHash).Return(true, false, nil).Once()

	in := p.input(t)

	_, err := p.svc.DeviceLogin(context.Background(), auth.DeviceLoginInput{DeviceInput: in, Email: "u1@example.com", Password: goodPass})
	require.ErrorIs(t, err, domain.ErrDeviceLimit)
	assert.Contains(t, err.Error(), "(2): sign one out first")
	assert.Equal(t, 2, p.repo.count())

	// A phone idle past the window counts no more.
	p.clock.add(31 * 24 * time.Hour)
	p.login(t)
}

func TestDeviceRefresh(t *testing.T) {
	ctx := context.Background()

	t.Run("rotates on every use", func(t *testing.T) {
		p := newPhones(t, nil)
		first := p.login(t)

		p.clock.add(2 * time.Hour)

		_, err := p.svc.AuthenticateDevice(ctx, first.Access)
		require.ErrorIs(t, err, domain.ErrUnauthenticated, "an access token lasts an hour")

		second, err := p.svc.RefreshDevice(ctx, first.Refresh, "1.2.3.4")
		require.NoError(t, err)
		assert.NotEqual(t, first.Refresh, second.Refresh)
		assert.NotEqual(t, first.Access, second.Access)
		assert.Equal(t, first.Device.ID, second.Device.ID)
		assert.Equal(t, p.clock.now(), second.Device.RefreshedAt)

		_, err = p.svc.AuthenticateDevice(ctx, second.Access)
		require.NoError(t, err)

		third, err := p.svc.RefreshDevice(ctx, second.Refresh, "1.2.3.4")
		require.NoError(t, err)

		_, err = p.svc.AuthenticateDevice(ctx, third.Access)
		require.NoError(t, err)
	})

	t.Run("a refresh token used twice signs the phone out", func(t *testing.T) {
		p := newPhones(t, nil)
		first := p.login(t)

		second, err := p.svc.RefreshDevice(ctx, first.Refresh, "1.2.3.4")
		require.NoError(t, err)

		p.clock.add(time.Minute + time.Second)

		_, err = p.svc.RefreshDevice(ctx, first.Refresh, "1.2.3.4")
		require.ErrorIs(t, err, domain.ErrUnauthenticated)
		assert.Contains(t, err.Error(), "used already")

		_, err = p.svc.AuthenticateDevice(ctx, second.Access)
		require.ErrorIs(t, err, domain.ErrUnauthenticated, "its tokens end at once")

		_, err = p.svc.RefreshDevice(ctx, second.Refresh, "1.2.3.4")
		require.ErrorIs(t, err, domain.ErrUnauthenticated, "the copy's too")

		assert.Equal(t, []domain.DeviceID{first.Device.ID}, p.told.ended, "its streams end")
	})

	refresh := func(t *testing.T, p phones, token string) auth.DeviceTokens {
		t.Helper()

		got, err := p.svc.RefreshDevice(ctx, token, "1.2.3.4")
		require.NoError(t, err)

		return got
	}

	signedOut := func(t *testing.T, p phones, token string) {
		t.Helper()

		_, err := p.svc.RefreshDevice(ctx, token, "1.2.3.4")
		require.ErrorIs(t, err, domain.ErrUnauthenticated)
		assert.Contains(t, err.Error(), "used already")
		assert.Len(t, p.told.ended, 1, "the phone is signed out")
	}

	t.Run("sent again within a minute, its answer lost, it gives new tokens in their place", func(t *testing.T) {
		p := newPhones(t, nil)
		first := p.login(t)
		lost := refresh(t, p, first.Refresh)

		// The access token from before still serves meanwhile, and is no use of the new one.
		_, err := p.svc.AuthenticateDevice(ctx, first.Access)
		require.NoError(t, err)

		p.clock.add(20 * time.Second)
		lostToo := refresh(t, p, first.Refresh)
		p.clock.add(40 * time.Second)
		got := refresh(t, p, first.Refresh)

		for _, tokens := range []auth.DeviceTokens{lost, lostToo} {
			_, err := p.svc.AuthenticateDevice(ctx, tokens.Access)
			require.ErrorIs(t, err, domain.ErrUnauthenticated, "replaced")
		}

		_, err = p.svc.AuthenticateDevice(ctx, got.Access)
		require.NoError(t, err)
		refresh(t, p, got.Refresh)
		assert.Empty(t, p.told.ended)
	})

	t.Run("sent again once the new access token was used, it signs the phone out", func(t *testing.T) {
		p := newPhones(t, nil)
		first := p.login(t)
		second := refresh(t, p, first.Refresh)

		_, err := p.svc.AuthenticateDevice(ctx, second.Access)
		require.NoError(t, err)

		signedOut(t, p, first.Refresh)
	})

	t.Run("sent again once the new refresh token was used, it signs the phone out", func(t *testing.T) {
		p := newPhones(t, nil)
		first := p.login(t)
		refresh(t, p, refresh(t, p, first.Refresh).Refresh)

		signedOut(t, p, first.Refresh)
	})

	t.Run("a refresh token replaced unused, shown by whoever holds it, signs the phone out", func(t *testing.T) {
		p := newPhones(t, nil)
		first := p.login(t)
		other := refresh(t, p, first.Refresh) // to a copy, or to the phone before a copy asked
		got := refresh(t, p, first.Refresh)

		signedOut(t, p, other.Refresh)

		_, err := p.svc.AuthenticateDevice(ctx, got.Access)
		require.ErrorIs(t, err, domain.ErrUnauthenticated, "neither stays signed in")
	})

	t.Run("rate limited by address, then by phone, the token left to use", func(t *testing.T) {
		refused := map[string]bool{}

		d := newDeps(t)
		d.limiter.EXPECT().Allow(mock.Anything).RunAndReturn(func(key string) bool { return !refused[key] })

		p := newPhonesWith(t, d, nil)
		first := p.login(t)

		refused["device-refresh:ip:5.6.7.8"] = true

		_, err := p.svc.RefreshDevice(ctx, first.Refresh, "5.6.7.8")
		require.ErrorIs(t, err, domain.ErrRateLimited)

		phone := "device-refresh:device:" + string(first.Device.ID)
		refused[phone] = true

		_, err = p.svc.RefreshDevice(ctx, first.Refresh, "1.2.3.4")
		require.ErrorIs(t, err, domain.ErrRateLimited)

		delete(refused, phone)

		_, err = p.svc.RefreshDevice(ctx, first.Refresh, "1.2.3.4")
		require.NoError(t, err, "a refused refresh leaves the token unused")
	})

	t.Run("a rotation that fails leaves the token to try again with", func(t *testing.T) {
		p := newPhones(t, nil)
		first := p.login(t)

		p.repo.rotateFails = errors.New("connection reset")

		_, err := p.svc.RefreshDevice(ctx, first.Refresh, "1.2.3.4")
		require.Error(t, err)

		second, err := p.svc.RefreshDevice(ctx, first.Refresh, "1.2.3.4")
		require.NoError(t, err, "the phone's retry is not taken for a copy")

		_, err = p.svc.AuthenticateDevice(ctx, second.Access)
		require.NoError(t, err)
		assert.Empty(t, p.told.ended, "still signed in")
	})

	t.Run("signed in while used within the window", func(t *testing.T) {
		p := newPhones(t, func(c *auth.Config) { c.DeviceIdleTTL = 30 * 24 * time.Hour })
		tokens := p.login(t)

		for range 3 {
			p.clock.add(29 * 24 * time.Hour)

			next, err := p.svc.RefreshDevice(ctx, tokens.Refresh, "1.2.3.4")
			require.NoError(t, err)

			tokens = next
		}

		p.clock.add(31 * 24 * time.Hour)

		_, err := p.svc.RefreshDevice(ctx, tokens.Refresh, "1.2.3.4")
		require.ErrorIs(t, err, domain.ErrUnauthenticated, "idle past the window")
	})

	t.Run("a lowered window applies at once", func(t *testing.T) {
		p := newPhones(t, nil)
		tokens := p.login(t)

		p.clock.add(30 * time.Minute)

		_, err := p.svc.AuthenticateDevice(ctx, tokens.Access)
		require.NoError(t, err)

		p.cfg.DeviceIdleTTL = 20 * time.Minute

		_, err = p.svc.AuthenticateDevice(ctx, tokens.Access)
		require.ErrorIs(t, err, domain.ErrUnauthenticated)

		_, err = p.svc.RefreshDevice(ctx, tokens.Refresh, "1.2.3.4")
		require.ErrorIs(t, err, domain.ErrUnauthenticated)
	})

	t.Run("a raised window applies at once too", func(t *testing.T) {
		p := newPhones(t, func(c *auth.Config) { c.DeviceIdleTTL = 30 * 24 * time.Hour })
		tokens := p.login(t)

		p.clock.add(45 * 24 * time.Hour)

		_, err := p.svc.RefreshDevice(ctx, tokens.Refresh, "1.2.3.4")
		require.ErrorIs(t, err, domain.ErrUnauthenticated, "idle past the window")

		list, err := p.svc.ListDevices(ctx, sessionPrincipal(p.user))
		require.NoError(t, err)
		assert.Empty(t, list)

		p.cfg.DeviceIdleTTL = 90 * 24 * time.Hour

		list, err = p.svc.ListDevices(ctx, sessionPrincipal(p.user))
		require.NoError(t, err)
		assert.Len(t, list, 1)

		_, err = p.svc.RefreshDevice(ctx, tokens.Refresh, "1.2.3.4")
		require.NoError(t, err, "listed and counted, so it refreshes too")
	})

	t.Run("refuses what is no refresh token", func(t *testing.T) {
		p := newPhones(t, nil)
		tokens := p.login(t)

		for _, tok := range []string{"", tokens.Access, "pdr_unknown", "pt_whatever"} {
			_, err := p.svc.RefreshDevice(ctx, tok, "1.2.3.4")
			require.ErrorIs(t, err, domain.ErrUnauthenticated, tok)
		}
	})

	t.Run("not for a disabled user", func(t *testing.T) {
		p := newPhones(t, nil)
		tokens := p.login(t)

		disabled := p.user
		disabled.DisabledAt = now

		d := newDeps(t)
		d.allow(true)
		d.hasher.EXPECT().Hash(mock.Anything).Return(dummyHash, nil).Once()
		d.users.EXPECT().ByID(mock.Anything, p.user.ID).Return(disabled, nil)

		svc, err := auth.New(auth.DefaultConfig(), auth.Repositories{Users: d.users, Devices: p.repo, Tx: d.tx}, d.hasher, d.limiter,
			logging.Noop(), auth.WithClock(p.clock.now))
		require.NoError(t, err)

		_, err = svc.RefreshDevice(ctx, tokens.Refresh, "1.2.3.4")
		require.ErrorIs(t, err, domain.ErrUnauthenticated)

		_, err = svc.AuthenticateDevice(ctx, tokens.Access)
		require.ErrorIs(t, err, domain.ErrUnauthenticated)
	})
}

func TestDevicePairing(t *testing.T) {
	ctx := context.Background()
	session := sessionPrincipal(user("u1", domain.RoleUser))

	t.Run("a code made at a browser signs one phone in", func(t *testing.T) {
		p := newPhones(t, nil)

		pairing, err := p.svc.CreatePairing(ctx, session)
		require.NoError(t, err)
		assert.Len(t, pairing.Code, 12)
		assert.Equal(t, now.Add(10*time.Minute), pairing.ExpiresAt)

		for h := range p.repo.pairings {
			assert.Len(t, h, 32, "kept as its hash")
		}

		// Typed in lower case, with dashes and spaces, and O for zero.
		typed := strings.ToLower(pairing.Code[:4] + "-" + pairing.Code[4:8] + " " + pairing.Code[8:])
		typed = strings.ReplaceAll(typed, "0", "o")

		in := p.input(t)

		out, err := p.svc.Pair(ctx, auth.PairInput{DeviceInput: in, Code: typed})
		require.NoError(t, err)
		assert.Equal(t, p.user.ID, out.Device.UserID)
		assert.Len(t, p.told.devices, 1, "the user is told")

		_, err = p.svc.Pair(ctx, auth.PairInput{DeviceInput: in, Code: pairing.Code})
		require.ErrorIs(t, err, domain.ErrInvalidPairingCode, "single use")
	})

	t.Run("for ten minutes", func(t *testing.T) {
		p := newPhones(t, nil)

		pairing, err := p.svc.CreatePairing(ctx, session)
		require.NoError(t, err)

		p.clock.add(10 * time.Minute)

		in := p.input(t)

		_, err = p.svc.Pair(ctx, auth.PairInput{DeviceInput: in, Code: pairing.Code})
		require.ErrorIs(t, err, domain.ErrInvalidPairingCode)
	})

	t.Run("a new code replaces the last", func(t *testing.T) {
		p := newPhones(t, nil)

		old, err := p.svc.CreatePairing(ctx, session)
		require.NoError(t, err)
		_, err = p.svc.CreatePairing(ctx, session)
		require.NoError(t, err)

		in := p.input(t)

		_, err = p.svc.Pair(ctx, auth.PairInput{DeviceInput: in, Code: old.Code})
		require.ErrorIs(t, err, domain.ErrInvalidPairingCode)
	})

	t.Run("only at a browser", func(t *testing.T) {
		p := newPhones(t, nil)
		phone := p.login(t)

		for name, who := range map[string]auth.Principal{
			"a token":        tokenPrincipal(p.user),
			"a phone":        {User: p.user, DeviceID: phone.Device.ID},
			"a signed phone": {User: p.user, DeviceID: phone.Device.ID, SteppedUp: true},
			"Telegram":       {User: p.user},
		} {
			_, err := p.svc.CreatePairing(ctx, who)
			require.ErrorIs(t, err, domain.ErrForbidden, name)
		}
	})

	t.Run("rate limited, and wrong codes refused", func(t *testing.T) {
		d := newDeps(t)
		d.limiter.EXPECT().Allow("pair:ip:1.2.3.4").Return(true).Once()
		d.limiter.EXPECT().Allow("pair:ip:1.2.3.4").Return(false).Once()
		d.hasher.EXPECT().Hash(mock.Anything).Return(dummyHash, nil).Once()

		svc, err := auth.New(auth.DefaultConfig(), auth.Repositories{Users: d.users, Devices: newFakeDevices(), Tx: d.tx}, d.hasher,
			d.limiter, logging.Noop())
		require.NoError(t, err)

		in := auth.DeviceInput{Name: "Pixel", Platform: domain.PlatformAndroid, SigningKey: newPhoneKey(t).public(t), IP: "1.2.3.4"}

		_, err = svc.Pair(ctx, auth.PairInput{DeviceInput: in, Code: "0000-0000-0000"})
		require.ErrorIs(t, err, domain.ErrInvalidPairingCode)

		_, err = svc.Pair(ctx, auth.PairInput{DeviceInput: in, Code: "0000-0000-0000"})
		require.ErrorIs(t, err, domain.ErrRateLimited)
	})
}

func TestDeviceManagement(t *testing.T) {
	ctx := context.Background()

	t.Run("listed at a browser or on a phone, never with a token", func(t *testing.T) {
		p := newPhones(t, nil)
		a := p.login(t)
		p.clock.add(time.Minute)
		b := p.login(t)

		list, err := p.svc.ListDevices(ctx, sessionPrincipal(p.user))
		require.NoError(t, err)
		require.Len(t, list, 2)
		assert.Equal(t, b.Device.ID, list[0].ID, "the newest first")

		list, err = p.svc.ListDevices(ctx, auth.Principal{User: p.user, DeviceID: a.Device.ID})
		require.NoError(t, err)
		assert.Len(t, list, 2)

		_, err = p.svc.ListDevices(ctx, tokenPrincipal(p.user))
		require.ErrorIs(t, err, domain.ErrForbidden)

		p.clock.add(31 * 24 * time.Hour)

		list, err = p.svc.ListDevices(ctx, sessionPrincipal(p.user))
		require.NoError(t, err)
		assert.Empty(t, list, "idle past the window: signed out")
	})

	t.Run("revoked at a browser, any of them; by a phone, itself alone", func(t *testing.T) {
		p := newPhones(t, nil)
		a := p.login(t)
		b := p.login(t)
		phoneA := auth.Principal{User: p.user, DeviceID: a.Device.ID}

		require.ErrorIs(t, p.svc.RevokeDevice(ctx, phoneA, b.Device.ID), domain.ErrForbidden, "another phone")
		require.ErrorIs(t, p.svc.RevokeDevice(ctx, tokenPrincipal(p.user), b.Device.ID), domain.ErrForbidden, "a token")
		require.ErrorIs(t, p.svc.RevokeDevice(ctx, auth.Principal{User: p.user}, b.Device.ID), domain.ErrForbidden, "Telegram")

		require.NoError(t, p.svc.RevokeDevice(ctx, phoneA, a.Device.ID), "signing itself out")
		require.NoError(t, p.svc.RevokeDevice(ctx, sessionPrincipal(p.user), b.Device.ID))

		for _, tok := range []auth.DeviceTokens{a, b} {
			_, err := p.svc.AuthenticateDevice(ctx, tok.Access)
			require.ErrorIs(t, err, domain.ErrUnauthenticated, "its tokens end at once")

			_, err = p.svc.RefreshDevice(ctx, tok.Refresh, "1.2.3.4")
			require.ErrorIs(t, err, domain.ErrUnauthenticated)
		}

		assert.Equal(t, []domain.DeviceID{a.Device.ID, b.Device.ID}, p.told.ended)

		require.ErrorIs(t, p.svc.RevokeDevice(ctx, sessionPrincipal(p.user), b.Device.ID), domain.ErrNotFound, "once")

		other := sessionPrincipal(user("u2", domain.RoleUser))
		c := p.login(t)
		require.ErrorIs(t, p.svc.RevokeDevice(ctx, other, c.Device.ID), domain.ErrNotFound, "never another user's")
	})

	t.Run("a new password signs every phone out, and drops the code out", func(t *testing.T) {
		p := newPhones(t, nil)
		phone := p.login(t)
		code := p.pairingOut(t)

		p.d.users.EXPECT().PasswordHash(mock.Anything, p.user.ID).Return(userHash, nil)
		p.d.hasher.EXPECT().Verify(goodPass, userHash).Return(true, false, nil).Once()
		p.d.hasher.EXPECT().Hash("a brand new passphrase").Return("$new", nil)
		p.d.users.EXPECT().SetPasswordHash(mock.Anything, p.user.ID, "$new", mock.Anything).Return(nil)
		p.d.sessions.EXPECT().DeleteForUser(mock.Anything, p.user.ID, domain.SessionID("sess-1")).Return(nil)

		require.NoError(t, p.svc.ChangePassword(ctx, sessionPrincipal(p.user), goodPass, "a brand new passphrase"))

		p.signedOut(t, phone, code)
	})

	t.Run("a reset signs every phone out, and drops the code out", func(t *testing.T) {
		d := newDeps(t)
		d.mail.EXPECT().SetUp().Return(true)
		d.mail.EXPECT().SendPasswordChanged(mock.Anything, "u1@example.com", now).Return(nil)

		p := newPhonesWith(t, d, nil, auth.WithAccountMail(d.mail))
		phone := p.login(t)
		code := p.pairingOut(t)

		p.d.hasher.EXPECT().Hash(newPass).Return("$new", nil)
		p.d.links.EXPECT().Take(mock.Anything, sha("tok"), domain.EmailTokenReset, now).Return(p.user.ID, nil)
		p.d.users.EXPECT().SetPasswordHash(mock.Anything, p.user.ID, "$new", now).Return(nil)
		p.d.links.EXPECT().DeleteForUser(mock.Anything, p.user.ID, domain.EmailTokenReset).Return(nil)
		p.d.sessions.EXPECT().DeleteForUser(mock.Anything, p.user.ID, domain.SessionID("")).Return(nil)

		_, err := p.svc.ResetPassword(ctx, "tok", newPass, "1.2.3.4")
		require.NoError(t, err)

		p.signedOut(t, phone, code)
	})

	t.Run("a disable signs every phone out, and drops the code out for when it ends", func(t *testing.T) {
		p := newPhones(t, nil)
		phone := p.login(t)
		code := p.pairingOut(t)

		yes := true

		p.d.users.EXPECT().LockActiveAdmins(mock.Anything).Return(1, nil)
		p.d.users.EXPECT().Update(mock.Anything, mock.MatchedBy(func(u domain.User) bool { return u.Disabled() })).Return(nil)
		p.d.sessions.EXPECT().DeleteForUser(mock.Anything, p.user.ID, domain.SessionID("")).Return(nil)

		_, err := p.svc.UpdateUser(ctx, sessionPrincipal(user("admin", domain.RoleAdmin)), p.user.ID, auth.UserUpdate{Disabled: &yes})
		require.NoError(t, err)

		// The users mock still has them enabled, as they are once an admin enables them
		// again within the code's ten minutes.
		p.signedOut(t, phone, code)
	})
}

// pairingOut is a pairing code made at a browser and not used yet.
func (p phones) pairingOut(t *testing.T) string {
	t.Helper()

	pairing, err := p.svc.CreatePairing(context.Background(), sessionPrincipal(p.user))
	require.NoError(t, err)

	return pairing.Code
}

// signedOut checks the phone is signed out, and the code made before signs no phone in.
func (p phones) signedOut(t *testing.T, phone auth.DeviceTokens, code string) {
	t.Helper()

	ctx := context.Background()

	_, err := p.svc.AuthenticateDevice(ctx, phone.Access)
	require.ErrorIs(t, err, domain.ErrUnauthenticated)

	_, err = p.svc.RefreshDevice(ctx, phone.Refresh, "1.2.3.4")
	require.ErrorIs(t, err, domain.ErrUnauthenticated)

	assert.Equal(t, []domain.DeviceID{phone.Device.ID}, p.told.ended)

	_, err = p.svc.Pair(ctx, auth.PairInput{DeviceInput: p.input(t), Code: code})
	require.ErrorIs(t, err, domain.ErrInvalidPairingCode, "a code made before signs no phone in after")
}

func TestDevicePrincipal(t *testing.T) {
	phone := auth.Principal{User: user("u1", domain.RoleUser), DeviceID: "d-1"}
	signed := phone
	signed.SteppedUp = true

	t.Run("reads and cancels orders, as the user, but is not them", func(t *testing.T) {
		assert.False(t, phone.Itself())
		assert.True(t, phone.FromPhone())

		for _, sc := range []domain.Scope{domain.ScopeRead, domain.ScopePaper, domain.ScopeLive} {
			assert.True(t, phone.Can(sc), sc)
		}

		for _, sc := range []domain.Scope{domain.ScopeBuild, domain.ScopeTasks, domain.ScopeData, domain.ScopeSettings, domain.ScopeAdmin} {
			assert.False(t, phone.Can(sc), sc)
		}

		assert.Equal(t, domain.Actor{}, phone.Actor(domain.ActorSwitchedOn), "the user did it, on their phone")
		assert.False(t, phone.SeesPersonal(), "as agents and tokens, unless the user lets them")
		assert.False(t, phone.MayDelete())
		require.ErrorIs(t, phone.NeedStepUp(), domain.ErrStepUpRequired)
	})

	t.Run("signed, it acts as the user at a browser would, for that request", func(t *testing.T) {
		assert.True(t, signed.Itself())
		assert.False(t, signed.ViaSession(), "never a browser's session")
		assert.True(t, signed.Can(domain.ScopeAdmin))
		require.NoError(t, signed.NeedStepUp())
	})

	t.Run("the others need no step-up", func(t *testing.T) {
		require.NoError(t, sessionPrincipal(phone.User).NeedStepUp())
		require.NoError(t, tokenPrincipal(phone.User).NeedStepUp())
		require.NoError(t, auth.Principal{User: phone.User, TokenID: "t-1", SteppedUp: true}.NeedStepUp())
		assert.False(t, auth.Principal{User: phone.User, TokenID: "t-1", SteppedUp: true}.Itself(), "only a phone steps up")
	})
}
