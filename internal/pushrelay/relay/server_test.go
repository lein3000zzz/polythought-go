package relay_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/pushrelay"
	"github.com/lein3000zzz/polythought-go/internal/pushrelay/relay"
)

// fakeFCM takes sends, answering with err while it is set.
type fakeFCM struct {
	mu   sync.Mutex
	sent []sent
	err  error
}

type sent struct {
	token, payload string
	ttl            time.Duration
}

func (f *fakeFCM) Send(_ context.Context, token, payload string, ttl time.Duration) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.err != nil {
		return "", f.err
	}

	f.sent = append(f.sent, sent{token: token, payload: payload, ttl: ttl})

	return "projects/p/messages/" + strconv.Itoa(len(f.sent)), nil
}

func (f *fakeFCM) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.err = err
}

func (f *fakeFCM) all() []sent {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]sent(nil), f.sent...)
}

type harness struct {
	srv    *httptest.Server
	server *relay.Server
	fcm    *fakeFCM
	store  *relay.Store
	now    *time.Time
	mu     *sync.Mutex
}

func newRelay(t *testing.T, cfg relay.Config) harness {
	t.Helper()

	store, err := relay.OpenStore(filepath.Join(t.TempDir(), "relay.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	now, mu := time.Now(), &sync.Mutex{}
	cfg.Now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()

		return now
	}

	fcm := &fakeFCM{}
	server := relay.NewServer(store, fcm, cfg, logging.Noop())
	srv := httptest.NewServer(server.Handler())
	t.Cleanup(srv.Close)

	return harness{srv: srv, server: server, fcm: fcm, store: store, now: &now, mu: mu}
}

func (r harness) clock() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()

	return *r.now
}

// registerFrom registers as the client at forwarded, through a trusted proxy, with the
// content type given: the status the relay answers.
func (r harness) registerFrom(t *testing.T, forwarded, contentType string) int {
	t.Helper()

	req, err := http.NewRequest(http.MethodPost, r.srv.URL+pushrelay.PathRegister, strings.NewReader("{}"))
	require.NoError(t, err)

	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	if forwarded != "" {
		req.Header.Set("X-Forwarded-For", forwarded)
	}

	status, _, _ := answer(t, req)

	return status
}

func (r harness) register(t *testing.T) pushrelay.Registration {
	t.Helper()

	reg, err := pushrelay.NewClient(r.srv.Client()).Register(context.Background(), r.srv.URL)
	require.NoError(t, err)

	return reg
}

// sealed is what a sealed alert looks like to the relay: an aes128gcm header with a P-256
// key as its key ID, and some ciphertext.
func sealed(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	b[20], b[21] = 65, 4

	return base64.RawURLEncoding.EncodeToString(b)
}

const token = "fcm-token_1:abc"

// signed is a push request signed as the protocol says, at the time given.
func signed(t *testing.T, url string, reg pushrelay.Registration, key []byte, at time.Time, nonce string, body []byte) *http.Request {
	t.Helper()

	req, err := http.NewRequest(http.MethodPost, url+pushrelay.PathPush, bytes.NewReader(body))
	require.NoError(t, err)

	ts := pushrelay.Timestamp(at)
	req.Header.Set(pushrelay.HeaderInstallation, reg.InstallationID)
	req.Header.Set(pushrelay.HeaderTimestamp, ts)
	req.Header.Set(pushrelay.HeaderNonce, nonce)
	req.Header.Set(pushrelay.HeaderSignature, pushrelay.Sign(key, http.MethodPost, pushrelay.PathPush, reg.InstallationID, ts, nonce, body))

	return req
}

func newNonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)

	return base64.RawURLEncoding.EncodeToString(b)
}

func keyOf(t *testing.T, reg pushrelay.Registration) []byte {
	t.Helper()

	key, err := base64.RawURLEncoding.DecodeString(reg.Key)
	require.NoError(t, err)

	return key
}

func pushBody(t *testing.T, p pushrelay.PushRequest) []byte {
	t.Helper()

	b, err := json.Marshal(p)
	require.NoError(t, err)

	return b
}

// answer sends req and reads the relay's answer.
func answer(t *testing.T, req *http.Request) (int, pushrelay.ErrorBody, http.Header) {
	t.Helper()

	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	defer func() { _ = res.Body.Close() }()

	var body pushrelay.ErrorBody
	raw, _ := io.ReadAll(res.Body)
	_ = json.Unmarshal(raw, &body)

	return res.StatusCode, body, res.Header
}

func TestRegister(t *testing.T) {
	t.Parallel()

	t.Run("gives an ID and a key, kept", func(t *testing.T) {
		t.Parallel()

		r := newRelay(t, relay.Config{})
		reg := r.register(t)

		in, found, err := r.store.Get(reg.InstallationID)
		require.NoError(t, err)
		require.True(t, found)
		assert.Equal(t, keyOf(t, reg), in.Key)
		assert.Len(t, in.Key, 32)

		other := r.register(t)
		assert.NotEqual(t, reg.InstallationID, other.InstallationID)
		assert.NotEqual(t, reg.Key, other.Key)

		n, err := r.store.Count()
		require.NoError(t, err)
		assert.Equal(t, 2, n)
	})

	t.Run("limited per address", func(t *testing.T) {
		t.Parallel()

		r := newRelay(t, relay.Config{RegistrationsPerIP: 2})
		r.register(t)
		r.register(t)

		_, err := pushrelay.NewClient(r.srv.Client()).Register(context.Background(), r.srv.URL)

		var relayErr *pushrelay.Error
		require.ErrorAs(t, err, &relayErr)
		assert.Equal(t, http.StatusTooManyRequests, relayErr.Status)
		assert.Equal(t, pushrelay.CodeRateLimited, relayErr.Code)
		assert.Equal(t, 30*time.Minute, relayErr.RetryAfter, "an hour over 2")
	})

	t.Run("by the client's address behind a trusted proxy, else the socket's", func(t *testing.T) {
		t.Parallel()

		r := newRelay(t, relay.Config{RegistrationsPerIP: 1, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}})

		register := func(forwarded string) int { return r.registerFrom(t, forwarded, "application/json") }

		assert.Equal(t, http.StatusCreated, register("203.0.113.7"))
		assert.Equal(t, http.StatusTooManyRequests, register("203.0.113.7"))
		assert.Equal(t, http.StatusTooManyRequests, register("203.0.113.7, 127.0.0.1"), "the proxy's own hop skipped")
		assert.Equal(t, http.StatusCreated, register("203.0.113.8"))
		assert.Equal(t, http.StatusCreated, register("198.51.100.1, 2001:db8::1"), "the rightmost address not trusted")
		assert.Equal(t, http.StatusTooManyRequests, register("198.51.100.2, 2001:db8::2"), "an IPv6 address counts by its /64")
	})

	t.Run("an untrusted proxy's header is ignored", func(t *testing.T) {
		t.Parallel()

		r := newRelay(t, relay.Config{RegistrationsPerIP: 1})

		for i, want := range []int{http.StatusCreated, http.StatusTooManyRequests} {
			assert.Equal(t, want, r.registerFrom(t, "203.0.113."+strconv.Itoa(i), "application/json"))
		}
	})

	t.Run("only as JSON, which no web page can send through its visitors", func(t *testing.T) {
		t.Parallel()

		r := newRelay(t, relay.Config{RegistrationsPerIP: 1})

		for _, contentType := range []string{"", "text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x"} {
			assert.Equal(t, http.StatusUnsupportedMediaType, r.registerFrom(t, "", contentType), contentType)
		}

		assert.Equal(t, http.StatusCreated, r.registerFrom(t, "", "application/json; charset=utf-8"), "the address's one, not used up by those")

		n, err := r.store.Count()
		require.NoError(t, err)
		assert.Equal(t, 1, n)
	})

	t.Run("an IPv6 /48 has a limit of its own, over its /64s", func(t *testing.T) {
		t.Parallel()

		r := newRelay(t, relay.Config{
			RegistrationsPerIP: 1, RegistrationsPerNetwork: 2, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")},
		})

		register := func(forwarded string) int { return r.registerFrom(t, forwarded, "application/json") }

		assert.Equal(t, http.StatusCreated, register("2001:db8:0:1::1"))
		assert.Equal(t, http.StatusCreated, register("2001:db8:0:2::1"))
		assert.Equal(t, http.StatusTooManyRequests, register("2001:db8:0:3::1"), "a third /64 of the same /48")
		assert.Equal(t, http.StatusCreated, register("2001:db8:1:1::1"), "another /48")
		assert.Equal(t, http.StatusCreated, register("203.0.113.1"), "IPv4 by its address")
	})

	t.Run("no limit for all addresses together unless set, so no one can use it up", func(t *testing.T) {
		t.Parallel()

		proxies := []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}

		r := newRelay(t, relay.Config{TrustedProxies: proxies})
		for i := range 100 {
			require.Equal(t, http.StatusCreated, r.registerFrom(t, "203.0.113."+strconv.Itoa(i), "application/json"), i)
		}

		r = newRelay(t, relay.Config{TrustedProxies: proxies, RegistrationsPerHour: 10})
		assert.Equal(t, http.StatusCreated, r.registerFrom(t, "203.0.113.1", "application/json"))
		assert.Equal(t, http.StatusTooManyRequests, r.registerFrom(t, "203.0.113.2", "application/json"), "set: an hour over 10, one at once")
	})
}

func TestUnusedInstallationsDropped(t *testing.T) {
	t.Parallel()

	r := newRelay(t, relay.Config{})
	now := r.clock()

	sentNow := r.register(t)
	_, err := pushrelay.NewClient(r.srv.Client()).Push(context.Background(), r.srv.URL, sentNow, pushrelay.PushRequest{Token: token, Payload: sealed(120)})
	require.NoError(t, err)

	in, _, err := r.store.Get(sentNow.InstallationID)
	require.NoError(t, err)
	assert.Equal(t, now.UTC(), in.UsedAt, "a send is its use")

	for _, in := range []relay.Installation{
		{ID: "made-today", CreatedAt: now.Add(-time.Hour)},
		{ID: "never-sent", CreatedAt: now.Add(-25 * time.Hour)},
		{ID: "sent-lately", CreatedAt: now.Add(-400 * 24 * time.Hour), UsedAt: now.Add(-80 * 24 * time.Hour)},
		{ID: "long-idle", CreatedAt: now.Add(-400 * 24 * time.Hour), UsedAt: now.Add(-91 * 24 * time.Hour)},
	} {
		in.Key = []byte("key")
		require.NoError(t, r.store.Add(in))
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	go r.server.Run(ctx)

	require.Eventually(t, func() bool {
		n, err := r.store.Count()
		return err == nil && n == 3
	}, 2*time.Second, time.Millisecond)

	for id, kept := range map[string]bool{
		sentNow.InstallationID: true, "made-today": true, "sent-lately": true, "never-sent": false, "long-idle": false,
	} {
		_, found, err := r.store.Get(id)
		require.NoError(t, err)
		assert.Equal(t, kept, found, id)
	}
}

func TestPush(t *testing.T) {
	t.Parallel()

	t.Run("a signed push goes to FCM", func(t *testing.T) {
		t.Parallel()

		r := newRelay(t, relay.Config{})
		reg := r.register(t)
		payload := sealed(200)

		res, err := pushrelay.NewClient(r.srv.Client()).Push(context.Background(), r.srv.URL+"/", reg,
			pushrelay.PushRequest{Token: token, Payload: payload, TTL: 600})
		require.NoError(t, err)
		assert.Equal(t, "projects/p/messages/1", res.MessageID)
		assert.Equal(t, []sent{{token: token, payload: payload, ttl: 10 * time.Minute}}, r.fcm.all())
	})

	t.Run("a day unless it says, and never past 28 days", func(t *testing.T) {
		t.Parallel()

		r := newRelay(t, relay.Config{})
		reg := r.register(t)
		c := pushrelay.NewClient(r.srv.Client())

		_, err := c.Push(context.Background(), r.srv.URL, reg, pushrelay.PushRequest{Token: token, Payload: sealed(120)})
		require.NoError(t, err)
		_, err = c.Push(context.Background(), r.srv.URL, reg, pushrelay.PushRequest{Token: token, Payload: sealed(120), TTL: 90 * 24 * 3600})
		require.NoError(t, err)

		got := r.fcm.all()
		assert.Equal(t, 24*time.Hour, got[0].ttl)
		assert.Equal(t, 28*24*time.Hour, got[1].ttl)
	})

	t.Run("signatures", func(t *testing.T) {
		t.Parallel()

		r := newRelay(t, relay.Config{})
		reg := r.register(t)
		body := pushBody(t, pushrelay.PushRequest{Token: token, Payload: sealed(120)})
		at := r.clock()

		wrongKey := bytes.Repeat([]byte{1}, 32)
		status, got, _ := answer(t, signed(t, r.srv.URL, reg, wrongKey, at, newNonce(), body))
		assert.Equal(t, http.StatusUnauthorized, status)
		assert.Equal(t, pushrelay.CodeBadSignature, got.Error, "another key")

		req := signed(t, r.srv.URL, reg, keyOf(t, reg), at, newNonce(), body)
		req.Body = io.NopCloser(bytes.NewReader(pushBody(t, pushrelay.PushRequest{Token: "someone-else", Payload: sealed(120)})))
		req.ContentLength = -1
		status, got, _ = answer(t, req)
		assert.Equal(t, http.StatusUnauthorized, status)
		assert.Equal(t, pushrelay.CodeBadSignature, got.Error, "another body")

		req = signed(t, r.srv.URL, reg, keyOf(t, reg), at, newNonce(), body)
		req.Header.Set(pushrelay.HeaderNonce, newNonce())
		status, got, _ = answer(t, req)
		assert.Equal(t, http.StatusUnauthorized, status)
		assert.Equal(t, pushrelay.CodeBadSignature, got.Error, "another nonce")

		req = signed(t, r.srv.URL, reg, keyOf(t, reg), at, newNonce(), body)
		req.Header.Del(pushrelay.HeaderSignature)
		status, got, _ = answer(t, req)
		assert.Equal(t, http.StatusUnauthorized, status)
		assert.Equal(t, pushrelay.CodeBadSignature, got.Error, "none")

		req = signed(t, r.srv.URL, reg, keyOf(t, reg), at, "short", body)
		status, got, _ = answer(t, req)
		assert.Equal(t, http.StatusUnauthorized, status)
		assert.Equal(t, pushrelay.CodeBadSignature, got.Error, "a nonce not of 16 octets")

		unknown := pushrelay.Registration{InstallationID: base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{9}, 16)), Key: reg.Key}
		status, got, _ = answer(t, signed(t, r.srv.URL, unknown, keyOf(t, reg), at, newNonce(), body))
		assert.Equal(t, http.StatusUnauthorized, status)
		assert.Equal(t, pushrelay.CodeUnknownInstallation, got.Error)

		assert.Empty(t, r.fcm.all(), "none was sent")

		status, _, _ = answer(t, signed(t, r.srv.URL, reg, keyOf(t, reg), at, newNonce(), body))
		assert.Equal(t, http.StatusOK, status)
	})

	t.Run("a request too old or from too far ahead is stale", func(t *testing.T) {
		t.Parallel()

		r := newRelay(t, relay.Config{})
		reg := r.register(t)
		body := pushBody(t, pushrelay.PushRequest{Token: token, Payload: sealed(120)})

		for _, at := range []time.Time{r.clock().Add(-6 * time.Minute), r.clock().Add(6 * time.Minute)} {
			status, got, _ := answer(t, signed(t, r.srv.URL, reg, keyOf(t, reg), at, newNonce(), body))
			assert.Equal(t, http.StatusUnauthorized, status)
			assert.Equal(t, pushrelay.CodeStale, got.Error)
		}

		status, _, _ := answer(t, signed(t, r.srv.URL, reg, keyOf(t, reg), r.clock().Add(-4*time.Minute), newNonce(), body))
		assert.Equal(t, http.StatusOK, status, "within 5 minutes")
	})

	t.Run("a request sent again is refused", func(t *testing.T) {
		t.Parallel()

		r := newRelay(t, relay.Config{})
		reg := r.register(t)
		body := pushBody(t, pushrelay.PushRequest{Token: token, Payload: sealed(120)})
		nonce, at := newNonce(), r.clock()

		status, _, _ := answer(t, signed(t, r.srv.URL, reg, keyOf(t, reg), at, nonce, body))
		assert.Equal(t, http.StatusOK, status)

		status, got, _ := answer(t, signed(t, r.srv.URL, reg, keyOf(t, reg), at, nonce, body))
		assert.Equal(t, http.StatusUnauthorized, status)
		assert.Equal(t, pushrelay.CodeReplayed, got.Error)

		other := pushBody(t, pushrelay.PushRequest{Token: token, Payload: sealed(130)})
		status, got, _ = answer(t, signed(t, r.srv.URL, reg, keyOf(t, reg), at, nonce, other))
		assert.Equal(t, http.StatusUnauthorized, status)
		assert.Equal(t, pushrelay.CodeReplayed, got.Error, "a nonce used once, whatever the body")

		assert.Len(t, r.fcm.all(), 1)
	})

	t.Run("limited per installation", func(t *testing.T) {
		t.Parallel()

		r := newRelay(t, relay.Config{SendsPerMinute: 1, SendBurst: 2})
		reg, other := r.register(t), r.register(t)
		c := pushrelay.NewClient(r.srv.Client())
		p := pushrelay.PushRequest{Token: token, Payload: sealed(120)}

		for range 2 {
			_, err := c.Push(context.Background(), r.srv.URL, reg, p)
			require.NoError(t, err)
		}

		_, err := c.Push(context.Background(), r.srv.URL, reg, p)

		var relayErr *pushrelay.Error
		require.ErrorAs(t, err, &relayErr)
		assert.Equal(t, http.StatusTooManyRequests, relayErr.Status)
		assert.Equal(t, pushrelay.CodeRateLimited, relayErr.Code)
		assert.Equal(t, time.Minute, relayErr.RetryAfter)

		_, err = c.Push(context.Background(), r.srv.URL, other, p)
		require.NoError(t, err, "another installation has its own limit")
	})

	t.Run("what FCM says", func(t *testing.T) {
		t.Parallel()

		r := newRelay(t, relay.Config{})
		reg := r.register(t)
		c := pushrelay.NewClient(r.srv.Client())
		p := pushrelay.PushRequest{Token: token, Payload: sealed(120)}

		for _, tt := range []struct {
			err        error
			status     int
			code       string
			retryAfter time.Duration
		}{
			{&relay.SendError{Status: 404, Code: "UNREGISTERED", Gone: true}, http.StatusGone, pushrelay.CodeTokenGone, 0},
			{&relay.SendError{Status: 429, Code: "QUOTA_EXCEEDED", Temporary: true, RetryAfter: 30 * time.Second}, http.StatusServiceUnavailable, pushrelay.CodeUnavailable, 30 * time.Second},
			{&relay.SendError{Status: 503, Code: "UNAVAILABLE", Temporary: true}, http.StatusServiceUnavailable, pushrelay.CodeUnavailable, time.Minute},
			{&relay.SendError{Status: 400, Code: "INVALID_ARGUMENT"}, http.StatusUnprocessableEntity, pushrelay.CodeRejected, 0},
			{&relay.SendError{Status: 403, Code: "SENDER_ID_MISMATCH"}, http.StatusUnprocessableEntity, pushrelay.CodeRejected, 0},
			{context.DeadlineExceeded, http.StatusServiceUnavailable, pushrelay.CodeUnavailable, time.Minute},
		} {
			r.fcm.fail(tt.err)

			_, err := c.Push(context.Background(), r.srv.URL, reg, p)

			var relayErr *pushrelay.Error
			require.ErrorAs(t, err, &relayErr)
			assert.Equal(t, tt.status, relayErr.Status, tt.err.Error())
			assert.Equal(t, tt.code, relayErr.Code, tt.err.Error())
			assert.Equal(t, tt.retryAfter, relayErr.RetryAfter, tt.err.Error())
		}
	})

	t.Run("what is not a push", func(t *testing.T) {
		t.Parallel()

		r := newRelay(t, relay.Config{})
		reg := r.register(t)

		for name, p := range map[string]pushrelay.PushRequest{
			"no token":          {Payload: sealed(120)},
			"not a token":       {Token: "a token\n", Payload: sealed(120)},
			"not base64url":     {Token: token, Payload: "a+b/c=="},
			"too short":         {Token: token, Payload: sealed(40)},
			"too long":          {Token: token, Payload: sealed(pushrelay.MaxPayload + 1)},
			"not sealed so":     {Token: token, Payload: base64.RawURLEncoding.EncodeToString(make([]byte, 200))},
			"a negative ttl":    {Token: token, Payload: sealed(120), TTL: -1},
			"plain text inside": {Token: token, Payload: base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("hello, phone ", 20)))},
		} {
			status, got, _ := answer(t, signed(t, r.srv.URL, reg, keyOf(t, reg), r.clock(), newNonce(), pushBody(t, p)))
			assert.Equal(t, http.StatusBadRequest, status, name)
			assert.Equal(t, pushrelay.CodeBadRequest, got.Error, name)
		}

		big := signed(t, r.srv.URL, reg, keyOf(t, reg), r.clock(), newNonce(), bytes.Repeat([]byte("x"), 9<<10))
		status, _, _ := answer(t, big)
		assert.Equal(t, http.StatusRequestEntityTooLarge, status)

		assert.Empty(t, r.fcm.all())
	})
}

func TestHealthAndMetrics(t *testing.T) {
	t.Parallel()

	r := newRelay(t, relay.Config{MetricsToken: "metrics-token"})
	reg := r.register(t)

	_, err := pushrelay.NewClient(r.srv.Client()).Push(context.Background(), r.srv.URL, reg, pushrelay.PushRequest{Token: token, Payload: sealed(120)})
	require.NoError(t, err)

	res, err := http.Get(r.srv.URL + pushrelay.PathHealth)
	require.NoError(t, err)
	_ = res.Body.Close()
	assert.Equal(t, http.StatusOK, res.StatusCode)

	res, err = http.Get(r.srv.URL + pushrelay.PathMetrics)
	require.NoError(t, err)
	_ = res.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, res.StatusCode, "metrics behind their token")

	req, err := http.NewRequest(http.MethodGet, r.srv.URL+pushrelay.PathMetrics, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer metrics-token")

	res, err = http.DefaultClient.Do(req)
	require.NoError(t, err)

	text, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()

	assert.Equal(t, http.StatusOK, res.StatusCode)
	assert.Contains(t, string(text), `pushrelay_sends_total{result="sent"} 1`)
	assert.Contains(t, string(text), `pushrelay_registrations_total{result="registered"} 1`)
	assert.Contains(t, string(text), "pushrelay_installations 1")
	assert.NotContains(t, string(text), token, "never a token")
}

func TestMetricsBehindAProxy(t *testing.T) {
	t.Parallel()

	get := func(r harness) int {
		res, err := http.Get(r.srv.URL + pushrelay.PathMetrics)
		require.NoError(t, err)
		_ = res.Body.Close()

		return res.StatusCode
	}

	assert.Equal(t, http.StatusOK, get(newRelay(t, relay.Config{})), "open, with no proxy and no token")

	proxied := newRelay(t, relay.Config{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}})
	assert.Equal(t, http.StatusUnauthorized, get(proxied), "closed behind a proxy, which the internet may reach through")
}

func TestStoreKeepsInstallations(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "relay.db")

	store, err := relay.OpenStore(file)
	require.NoError(t, err)
	require.NoError(t, store.Add(relay.Installation{ID: "a", Key: []byte("key"), CreatedAt: time.Unix(100, 0).UTC()}))
	require.Error(t, store.Add(relay.Installation{ID: "a", Key: []byte("other")}), "an ID is never given twice")
	require.NoError(t, store.Close())

	store, err = relay.OpenStore(file)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	in, found, err := store.Get("a")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, []byte("key"), in.Key)

	_, found, err = store.Get("b")
	require.NoError(t, err)
	assert.False(t, found)
}
