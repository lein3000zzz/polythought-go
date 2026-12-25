package webpush

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/webhook"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/pushrelay"
	"github.com/lein3000zzz/polythought-go/internal/pushrelay/relay"
)

// phone is a phone's push keys, to open what is sent to it.
type phone struct {
	key  *ecdh.PrivateKey
	auth []byte
}

func newPhone(t *testing.T) phone {
	t.Helper()

	key, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)

	auth := make([]byte, 16)
	_, _ = rand.Read(auth)

	return phone{key: key, auth: auth}
}

func (p phone) target(kind domain.PushKind, address string) domain.PushTarget {
	return domain.PushTarget{DeviceID: "dev-1", UserID: "alice", Kind: kind, Address: address, P256DH: p.key.PublicKey().Bytes(), Auth: p.auth}
}

func (p phone) open(t *testing.T, body []byte) string {
	t.Helper()

	plain, err := Decrypt(body, p.key, p.auth)
	require.NoError(t, err)

	return string(plain)
}

// fcm stands in for FCM behind a real relay.
type fcm struct {
	mu   sync.Mutex
	sent []string // payloads
	err  error
}

func (f *fcm) Send(_ context.Context, _, payload string, _ time.Duration) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.err != nil {
		return "", f.err
	}

	f.sent = append(f.sent, payload)

	return "projects/p/messages/1", nil
}

func (f *fcm) payloads() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), f.sent...)
}

func (f *fcm) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.err = err
}

type testRelay struct {
	srv   *httptest.Server
	fcm   *fcm
	store *relay.Store
}

func newTestRelay(t *testing.T) testRelay {
	t.Helper()

	store, err := relay.OpenStore(filepath.Join(t.TempDir(), "relay.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	f := &fcm{}
	srv := httptest.NewServer(relay.NewServer(store, f, relay.Config{}, logging.Noop()).Handler())
	t.Cleanup(srv.Close)

	return testRelay{srv: srv, fcm: f, store: store}
}

func (r testRelay) installations(t *testing.T) int {
	t.Helper()

	n, err := r.store.Count()
	require.NoError(t, err)

	return n
}

// settings stands in for the instance's settings: the relay's address and the
// registration kept.
type settings struct {
	mu      sync.Mutex
	relay   string
	saved   string
	saves   int
	saveErr error
	private bool
	key     string
	keys    int
	contact string
}

func (s *settings) get(read func() string) func() string {
	return func() string {
		s.mu.Lock()
		defer s.mu.Unlock()

		return read()
	}
}

func newSender(t *testing.T, st *settings) *Sender {
	t.Helper()

	s, err := New(observability.NoopUtility(), Config{
		RelayURL:     st.get(func() string { return st.relay }),
		Registration: st.get(func() string { return st.saved }),
		Save: func(_ context.Context, saved string) error {
			st.mu.Lock()
			defer st.mu.Unlock()

			if st.saveErr != nil {
				return st.saveErr
			}

			st.saved = saved
			st.saves++

			return nil
		},
		Key: st.get(func() string { return st.key }),
		SaveKey: func(_ context.Context, key string) error {
			st.mu.Lock()
			defer st.mu.Unlock()

			if st.saveErr != nil {
				return st.saveErr
			}

			st.key = key
			st.keys++

			return nil
		},
		Contact: st.contact,
		AllowPrivate: func() bool {
			st.mu.Lock()
			defer st.mu.Unlock()

			return st.private
		},
		TTL: time.Hour,
	})
	require.NoError(t, err)

	return s
}

func TestPushThroughTheRelay(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	p := newPhone(t)

	t.Run("registers on first use, keeps it, and the phone reads what comes", func(t *testing.T) {
		t.Parallel()

		r := newTestRelay(t)
		st := &settings{relay: r.srv.URL + "/"}
		s := newSender(t, st)

		require.NoError(t, s.Push(ctx, p.target(domain.PushFCM, "tok-1"), []byte(`{"title":"Spreads failed"}`)))
		require.NoError(t, s.Push(ctx, p.target(domain.PushFCM, "tok-1"), []byte(`{"title":"again"}`)))

		assert.Equal(t, 1, r.installations(t), "registered once")
		assert.Equal(t, 1, st.saves)

		saved, err := pushrelay.ParseSaved(st.saved)
		require.NoError(t, err)
		assert.Equal(t, r.srv.URL, saved.Relay)

		got := r.fcm.payloads()
		require.Len(t, got, 2)

		body, err := base64.RawURLEncoding.DecodeString(got[0])
		require.NoError(t, err)
		assert.Equal(t, `{"title":"Spreads failed"}`, p.open(t, body))
		assert.Len(t, body, Overhead+256, "padded to 256")
	})

	t.Run("registers again with another relay, or one that lost it", func(t *testing.T) {
		t.Parallel()

		first, second := newTestRelay(t), newTestRelay(t)
		st := &settings{relay: first.srv.URL}
		s := newSender(t, st)

		require.NoError(t, s.Push(ctx, p.target(domain.PushFCM, "tok-1"), []byte("x")))

		st.mu.Lock()
		st.relay = second.srv.URL
		st.mu.Unlock()

		require.NoError(t, s.Push(ctx, p.target(domain.PushFCM, "tok-1"), []byte("y")))
		assert.Equal(t, 1, second.installations(t))
		assert.Len(t, second.fcm.payloads(), 1)

		// A relay that lost its installations: registered again, once, and sent.
		fresh := newTestRelay(t)
		st.mu.Lock()
		saved, err := pushrelay.ParseSaved(st.saved)
		require.NoError(t, err)
		saved.Relay = fresh.srv.URL
		st.relay, st.saved = fresh.srv.URL, saved.String()
		st.mu.Unlock()

		require.NoError(t, s.Push(ctx, p.target(domain.PushFCM, "tok-1"), []byte("z")))
		assert.Equal(t, 1, fresh.installations(t))
		assert.Len(t, fresh.fcm.payloads(), 1)
	})

	t.Run("kept in memory when it cannot be saved", func(t *testing.T) {
		t.Parallel()

		r := newTestRelay(t)
		st := &settings{relay: r.srv.URL, saveErr: errors.New("set by the environment")}
		s := newSender(t, st)

		for range 3 {
			require.NoError(t, s.Push(ctx, p.target(domain.PushFCM, "tok-1"), []byte("x")))
		}

		assert.Equal(t, 1, r.installations(t))
	})

	t.Run("what the relay says of a send", func(t *testing.T) {
		t.Parallel()

		r := newTestRelay(t)
		s := newSender(t, &settings{relay: r.srv.URL})
		target := p.target(domain.PushFCM, "tok-1")

		r.fcm.fail(&relay.SendError{Status: 404, Code: "UNREGISTERED", Gone: true})
		require.ErrorIs(t, s.Push(ctx, target, []byte("x")), domain.ErrPushGone)

		r.fcm.fail(&relay.SendError{Status: 503, Code: "UNAVAILABLE", Temporary: true, RetryAfter: 40 * time.Second})

		var later *domain.PushLater
		require.ErrorAs(t, s.Push(ctx, target, []byte("x")), &later)
		assert.Equal(t, 40*time.Second, later.After)

		r.fcm.fail(&relay.SendError{Status: 400, Code: "INVALID_ARGUMENT"})
		err := s.Push(ctx, target, []byte("x"))
		require.Error(t, err)
		require.NotErrorAs(t, err, &later, "refused for good")
		require.NotErrorIs(t, err, domain.ErrPushGone)
	})

	t.Run("a relay that cannot be reached is tried later", func(t *testing.T) {
		t.Parallel()

		r := newTestRelay(t)
		r.srv.Close()

		var later *domain.PushLater
		require.ErrorAs(t, newSender(t, &settings{relay: r.srv.URL}).Push(ctx, p.target(domain.PushFCM, "tok-1"), []byte("x")), &later)
	})

	t.Run("an alert too long for FCM is refused before it goes", func(t *testing.T) {
		t.Parallel()

		r := newTestRelay(t)
		err := newSender(t, &settings{relay: r.srv.URL}).Push(ctx, p.target(domain.PushFCM, "tok-1"), make([]byte, pushrelay.MaxPayload))
		require.ErrorIs(t, err, ErrTooLong)
		assert.Zero(t, r.installations(t))
	})
}

// endpoint is a UnifiedPush endpoint, answering with status while set.
type endpoint struct {
	mu      sync.Mutex
	bodies  [][]byte
	headers []http.Header
	status  int
	header  http.Header
}

func (e *endpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)

	e.mu.Lock()
	defer e.mu.Unlock()

	e.bodies = append(e.bodies, body)
	e.headers = append(e.headers, r.Header.Clone())

	for k, v := range e.header {
		w.Header()[k] = v
	}

	w.WriteHeader(e.status)
}

func (e *endpoint) answer(status int, header http.Header) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.status, e.header = status, header
}

func TestPushToAnEndpoint(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	p := newPhone(t)

	t.Run("a Web Push request the phone opens", func(t *testing.T) {
		t.Parallel()

		e := &endpoint{status: http.StatusCreated}
		srv := httptest.NewServer(e)
		t.Cleanup(srv.Close)

		s := newSender(t, &settings{private: true}) // a distributor on the same network, over http

		require.NoError(t, s.Push(ctx, p.target(domain.PushUnifiedPush, srv.URL+"/upAbC?up=1"), []byte(`{"title":"hi"}`)))

		require.Len(t, e.bodies, 1)
		assert.Equal(t, `{"title":"hi"}`, p.open(t, e.bodies[0]))
		assert.Equal(t, "aes128gcm", e.headers[0].Get("Content-Encoding"))
		assert.Equal(t, "3600", e.headers[0].Get("TTL"))
		assert.Equal(t, "application/octet-stream", e.headers[0].Get("Content-Type"))
	})

	t.Run("signed with the server's key, made once and kept", func(t *testing.T) {
		t.Parallel()

		e := &endpoint{status: http.StatusCreated}
		srv := httptest.NewServer(e)
		t.Cleanup(srv.Close)

		st := &settings{private: true, contact: "https://example.com/contact"}
		s := newSender(t, st)

		// Phones asking for it at once, before there is one: all told of the same.
		public := make([]string, 8)

		var wg sync.WaitGroup
		for i := range public {
			wg.Go(func() { public[i], _ = s.PublicKey(ctx) })
		}

		wg.Wait()

		for _, k := range public {
			assert.Len(t, k, 87)
			assert.Equal(t, public[0], k)
		}

		assert.Equal(t, 1, st.keys)

		require.NoError(t, s.Push(ctx, p.target(domain.PushUnifiedPush, srv.URL+"/up?secret=1"), []byte("x")))

		signed := e.headers[0].Get("Authorization")
		token, found := strings.CutPrefix(signed, "vapid t=")
		require.True(t, found, signed)

		token, k, _ := strings.Cut(token, ", k=")
		assert.Equal(t, public[0], k)

		parts := strings.Split(token, ".")
		require.Len(t, parts, 3)

		raw, err := base64.RawURLEncoding.DecodeString(parts[1])
		require.NoError(t, err)

		var claims struct{ Aud, Sub string }
		require.NoError(t, json.Unmarshal(raw, &claims))
		assert.Equal(t, srv.URL, claims.Aud, "the origin alone, not the phone's address")
		assert.Equal(t, "https://example.com/contact", claims.Sub)

		// After a restart, the key kept.
		again, err := newSender(t, st).PublicKey(ctx)
		require.NoError(t, err)
		assert.Equal(t, public[0], again)

		// Cleared: another is made.
		st.mu.Lock()
		st.key = ""
		st.mu.Unlock()

		again, err = s.PublicKey(ctx)
		require.NoError(t, err)
		assert.NotEqual(t, public[0], again)
	})

	t.Run("a key that cannot be kept is given to no phone", func(t *testing.T) {
		t.Parallel()

		e := &endpoint{status: http.StatusCreated}
		srv := httptest.NewServer(e)
		t.Cleanup(srv.Close)

		s := newSender(t, &settings{private: true, saveErr: errors.New("the database is down")})

		_, err := s.PublicKey(ctx)
		require.ErrorContains(t, err, "the database is down")
		require.ErrorContains(t, s.Push(ctx, p.target(domain.PushUnifiedPush, srv.URL+"/up"), []byte("x")), "the database is down")
		assert.Empty(t, e.bodies)
	})

	t.Run("over https, through the guard", func(t *testing.T) {
		t.Parallel()

		e := &endpoint{status: http.StatusCreated}
		srv := httptest.NewTLSServer(e)
		t.Cleanup(srv.Close)

		trusting := func(s *Sender) *Sender {
			s.guarded.Transport.(*http.Transport).TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig
			return s
		}

		s := trusting(newSender(t, &settings{private: true}))
		require.NoError(t, s.Push(ctx, p.target(domain.PushUnifiedPush, srv.URL+"/up"), []byte("x")))
		assert.Len(t, e.bodies, 1)

		// Inside the network, while private addresses are not allowed: never.
		s = trusting(newSender(t, &settings{}))
		err := s.Push(ctx, p.target(domain.PushUnifiedPush, srv.URL+"/up"), []byte("x"))
		require.ErrorIs(t, err, webhook.ErrForbiddenAddress)

		var later *domain.PushLater
		require.NotErrorAs(t, err, &later, "not tried again")
		assert.NotContains(t, err.Error(), "/up", "the endpoint's path is the phone's secret")
		assert.Len(t, e.bodies, 1)
	})

	t.Run("plain http only inside, and only while allowed", func(t *testing.T) {
		t.Parallel()

		e := &endpoint{status: http.StatusCreated}
		srv := httptest.NewServer(e)
		t.Cleanup(srv.Close)

		err := newSender(t, &settings{}).Push(ctx, p.target(domain.PushUnifiedPush, srv.URL+"/up"), []byte("x"))
		require.ErrorIs(t, err, webhook.ErrForbiddenAddress)
		assert.Empty(t, e.bodies)
	})

	t.Run("what an endpoint says", func(t *testing.T) {
		t.Parallel()

		e := &endpoint{}
		srv := httptest.NewServer(e)
		t.Cleanup(srv.Close)

		s := newSender(t, &settings{private: true})
		target := p.target(domain.PushUnifiedPush, srv.URL+"/up")

		for _, status := range []int{http.StatusNotFound, http.StatusGone} {
			e.answer(status, nil)
			require.ErrorIs(t, s.Push(ctx, target, []byte("x")), domain.ErrPushGone, status)
		}

		var later *domain.PushLater

		e.answer(http.StatusTooManyRequests, http.Header{"Retry-After": {"12"}})
		require.ErrorAs(t, s.Push(ctx, target, []byte("x")), &later)
		assert.Equal(t, 12*time.Second, later.After)

		e.answer(http.StatusBadGateway, nil)
		require.ErrorAs(t, s.Push(ctx, target, []byte("x")), &later)

		e.answer(http.StatusRequestEntityTooLarge, nil)
		err := s.Push(ctx, target, []byte("x"))
		require.Error(t, err)
		require.NotErrorAs(t, err, &later)
		require.NotErrorIs(t, err, domain.ErrPushGone)
	})

	t.Run("a redirect is not followed", func(t *testing.T) {
		t.Parallel()

		var followed bool

		other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
		t.Cleanup(other.Close)

		e := &endpoint{status: http.StatusTemporaryRedirect, header: http.Header{"Location": {other.URL + "/elsewhere"}}}
		srv := httptest.NewServer(e)
		t.Cleanup(srv.Close)

		err := newSender(t, &settings{private: true}).Push(ctx, p.target(domain.PushUnifiedPush, srv.URL+"/up"), []byte("x"))
		require.ErrorIs(t, err, errRedirected)
		assert.False(t, followed)
	})

	t.Run("not an endpoint", func(t *testing.T) {
		t.Parallel()

		err := newSender(t, &settings{private: true}).Push(ctx, p.target(domain.PushUnifiedPush, "ftp://example.com/up"), []byte("x"))
		require.Error(t, err)
		assert.True(t, strings.Contains(err.Error(), "endpoint"))
	})
}

func TestPadding(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 255, padding(1, MaxPlaintext))
	assert.Equal(t, 0, padding(256, MaxPlaintext))
	assert.Equal(t, 255, padding(257, MaxPlaintext))
	assert.Equal(t, 10, padding(2887, 2897), "never past the limit")
	assert.Equal(t, 0, padding(2897, 2897))
}

func TestEndpointsAnswerSoon(t *testing.T) {
	t.Parallel()

	s := newSender(t, &settings{})

	// An endpoint is the phone's choice and may never answer: it holds a send for 5
	// seconds at most.
	for _, c := range []*http.Client{s.guarded, s.local} {
		assert.Equal(t, 5*time.Second, c.Timeout)
		assert.Equal(t, 5*time.Second, c.Transport.(*http.Transport).ResponseHeaderTimeout)
	}
}
