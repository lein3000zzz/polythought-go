package auth_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
)

// The canonical form is what the app builds byte for byte: a change here breaks every app.
func TestStepUpMessage(t *testing.T) {
	assert.Equal(t,
		"polythought-step-up-v1\nhttps://polythought.example.com\nPOST\n/api/v1/workflows/w-1/activate?reason=rain\n"+
			"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\nn0nce",
		auth.StepUpMessage("https://polythought.example.com", "post", "/api/v1/workflows/w-1/activate?reason=rain", nil, "n0nce"))

	assert.Equal(t,
		"polythought-step-up-v1\nhttp://192.168.1.20:3000\nPUT\n/api/v1/me/kill-switch\n"+
			"fae7a2b3bc0705d7bd4244a41859c820fe95c6371507ed460d1f9d81fcc2a967\nabc",
		auth.StepUpMessage("http://192.168.1.20:3000", "PUT", "/api/v1/me/kill-switch", []byte(`{"on":false}`), "abc"))
}

func TestStepUpOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"https://polythought.example.com":          "https://polythought.example.com",
		"https://Polythought.Example.com/":         "https://polythought.example.com",
		"https://polythought.example.com:443/app/": "https://polythought.example.com",
		"http://localhost:80":                      "http://localhost",
		"http://192.168.1.20:3000":                 "http://192.168.1.20:3000",
		"HTTPS://example.com:8443":                 "https://example.com:8443",
		"http://[::1]:8080":                        "http://[::1]:8080",
	} {
		got, err := auth.StepUpOrigin(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}

	for _, in := range []string{"", "example.com", "://x", "https://"} {
		_, err := auth.StepUpOrigin(in)
		require.Error(t, err, in)
	}
}

func TestStepUp(t *testing.T) {
	ctx := context.Background()
	body := []byte(`{"on":false}`)

	setup := func(t *testing.T) (phones, auth.Principal) {
		t.Helper()

		p := newPhones(t, nil)
		tokens := p.login(t)

		principal, err := p.svc.AuthenticateDevice(ctx, tokens.Access)
		require.NoError(t, err)

		return p, principal
	}

	challenge := func(t *testing.T, p phones, phone auth.Principal) string {
		t.Helper()

		ch, err := p.svc.Challenge(ctx, phone)
		require.NoError(t, err)
		assert.Equal(t, p.clock.now().Add(time.Minute), ch.ExpiresAt)

		return ch.Nonce
	}

	t.Run("a signature of the request verifies, once", func(t *testing.T) {
		p, phone := setup(t)
		nonce := challenge(t, p, phone)
		sig := p.key.sign(t, "PUT", "/api/v1/me/kill-switch", body, nonce)

		require.NoError(t, p.svc.VerifyStepUp(ctx, phone, "PUT", "/api/v1/me/kill-switch", body, nonce, sig))

		err := p.svc.VerifyStepUp(ctx, phone, "PUT", "/api/v1/me/kill-switch", body, nonce, sig)
		require.ErrorIs(t, err, domain.ErrStepUpInvalid, "replayed: the nonce is burnt")
	})

	t.Run("r and s as WebCrypto gives them", func(t *testing.T) {
		p, phone := setup(t)
		nonce := challenge(t, p, phone)

		digest := sha256.Sum256([]byte(auth.StepUpMessage(origin, "POST", "/api/v1/workflows/w-1/run", nil, nonce)))
		r, s, err := ecdsa.Sign(rand.Reader, p.key.priv, digest[:])
		require.NoError(t, err)

		raw := make([]byte, 64)
		r.FillBytes(raw[:32])
		s.FillBytes(raw[32:])

		require.NoError(t, p.svc.VerifyStepUp(ctx, phone, "POST", "/api/v1/workflows/w-1/run", nil, nonce,
			base64.RawStdEncoding.EncodeToString(raw)))
	})

	t.Run("refused, and the nonce burnt, when anything differs", func(t *testing.T) {
		other := newPhoneKey(t)

		for name, tt := range map[string]struct {
			origin, method, path string
			body                 []byte
			key                  *phoneKey
		}{
			"a tampered body":   {method: "PUT", path: "/api/v1/me/kill-switch", body: []byte(`{"on":true }`)},
			"another path":      {method: "PUT", path: "/api/v1/me/kill-switch?x=1", body: body},
			"another method":    {method: "POST", path: "/api/v1/me/kill-switch", body: body},
			"another phone key": {method: "PUT", path: "/api/v1/me/kill-switch", body: body, key: &other},
			// A server the phone also signs in to hands out this server's nonce as its own.
			"another server": {origin: "https://other.example", method: "PUT", path: "/api/v1/me/kill-switch", body: body},
			"no server":      {origin: "-", method: "PUT", path: "/api/v1/me/kill-switch", body: body},
		} {
			t.Run(name, func(t *testing.T) {
				p, phone := setup(t)
				nonce := challenge(t, p, phone)

				key := p.key
				if tt.key != nil {
					key = *tt.key
				}

				signedFor := origin

				switch tt.origin {
				case "":
				case "-":
					signedFor = ""
				default:
					signedFor = tt.origin
				}

				sig := key.signFor(t, signedFor, tt.method, tt.path, tt.body, nonce)

				err := p.svc.VerifyStepUp(ctx, phone, "PUT", "/api/v1/me/kill-switch", body, nonce, sig)
				require.ErrorIs(t, err, domain.ErrStepUpInvalid)

				good := p.key.sign(t, "PUT", "/api/v1/me/kill-switch", body, nonce)
				err = p.svc.VerifyStepUp(ctx, phone, "PUT", "/api/v1/me/kill-switch", body, nonce, good)
				require.ErrorIs(t, err, domain.ErrStepUpInvalid, "burnt by the failure")
			})
		}
	})

	t.Run("a nonce lasts a minute, and is its phone's alone", func(t *testing.T) {
		p, phone := setup(t)
		nonce := challenge(t, p, phone)
		sig := p.key.sign(t, "PUT", "/api/v1/me/kill-switch", body, nonce)

		second := p.login(t)
		other := auth.Principal{User: p.user, DeviceID: second.Device.ID, DeviceName: "Pixel 9"}
		require.ErrorIs(t, p.svc.VerifyStepUp(ctx, other, "PUT", "/api/v1/me/kill-switch", body, nonce, sig), domain.ErrStepUpInvalid)

		later := challenge(t, p, phone)
		p.clock.add(time.Minute)

		sig = p.key.sign(t, "PUT", "/api/v1/me/kill-switch", body, later)
		require.ErrorIs(t, p.svc.VerifyStepUp(ctx, phone, "PUT", "/api/v1/me/kill-switch", body, later, sig), domain.ErrStepUpInvalid)
	})

	t.Run("unsigned, it says how to sign", func(t *testing.T) {
		p, phone := setup(t)

		err := p.svc.VerifyStepUp(ctx, phone, "PUT", "/api/v1/me/kill-switch", body, "", "")
		require.ErrorIs(t, err, domain.ErrStepUpRequired)
		assert.Contains(t, err.Error(), "POST /api/v1/devices/challenge")

		nonce := challenge(t, p, phone)
		require.ErrorIs(t, p.svc.VerifyStepUp(ctx, phone, "PUT", "/api/v1/me/kill-switch", body, nonce, "not base64!"), domain.ErrStepUpInvalid)
	})

	t.Run("only phones are given nonces, and sign", func(t *testing.T) {
		p, _ := setup(t)

		for name, who := range map[string]auth.Principal{
			"a session": sessionPrincipal(p.user), "a token": tokenPrincipal(p.user),
		} {
			_, err := p.svc.Challenge(ctx, who)
			require.ErrorIs(t, err, domain.ErrForbidden, name)

			require.ErrorIs(t, p.svc.VerifyStepUp(ctx, who, "PUT", "/x", nil, "n", "s"), domain.ErrForbidden, name)
		}
	})

	t.Run("nonces have a limit of their own", func(t *testing.T) {
		p := newPhones(t, nil, auth.WithChallengeLimiter(limitTo(0)))
		phone, err := p.svc.AuthenticateDevice(ctx, p.login(t).Access)
		require.NoError(t, err)

		_, err = p.svc.Challenge(ctx, phone)
		require.ErrorIs(t, err, domain.ErrRateLimited, "the sign-in limiter allows all here")
	})

	t.Run("none verifies on a server whose origin is not set", func(t *testing.T) {
		p := newPhones(t, nil, auth.WithStepUpOrigin(""))
		phone, err := p.svc.AuthenticateDevice(ctx, p.login(t).Access)
		require.NoError(t, err)

		nonce := challenge(t, p, phone)
		sig := p.key.signFor(t, "", "PUT", "/api/v1/me/kill-switch", body, nonce)

		err = p.svc.VerifyStepUp(ctx, phone, "PUT", "/api/v1/me/kill-switch", body, nonce, sig)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no origin")
	})

	t.Run("a phone signed out has no nonces left", func(t *testing.T) {
		p, phone := setup(t)
		nonce := challenge(t, p, phone)
		sig := p.key.sign(t, "PUT", "/api/v1/me/kill-switch", body, nonce)

		require.NoError(t, p.svc.RevokeDevice(ctx, sessionPrincipal(p.user), phone.DeviceID))
		require.ErrorIs(t, p.svc.VerifyStepUp(ctx, phone, "PUT", "/api/v1/me/kill-switch", body, nonce, sig), domain.ErrStepUpInvalid)
	})
}

// limitTo allows the first n of each key.
func limitTo(n int) *countingLimiter { return &countingLimiter{most: n, seen: map[string]int{}} }

type countingLimiter struct {
	mu   sync.Mutex
	most int
	seen map[string]int
}

func (l *countingLimiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.seen[key]++

	return l.seen[key] <= l.most
}
