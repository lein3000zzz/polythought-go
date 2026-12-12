package relay_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/pushrelay/relay"
)

// fakeGoogle is Google's token endpoint and FCM's API, as far as the relay uses them.
type fakeGoogle struct {
	srv    *httptest.Server
	tokens atomic.Int32

	mu       sync.Mutex
	messages []map[string]any
	auth     []string
	status   int
	body     string
	header   http.Header
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	t.Helper()

	g := &fakeGoogle{status: http.StatusOK}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		assert.Equal(t, "urn:ietf:params:oauth:grant-type:jwt-bearer", r.PostForm.Get("grant_type"))
		assert.NotEmpty(t, r.PostForm.Get("assertion"))

		g.tokens.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"access-1","token_type":"Bearer","expires_in":3600}`)
	})
	mux.HandleFunc("POST /v1/projects/the-app/messages:send", func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&m))

		g.mu.Lock()
		defer g.mu.Unlock()

		g.messages = append(g.messages, m)
		g.auth = append(g.auth, r.Header.Get("Authorization"))

		for k, v := range g.header {
			w.Header()[k] = v
		}

		w.WriteHeader(g.status)

		if g.status == http.StatusOK {
			_, _ = io.WriteString(w, `{"name":"projects/the-app/messages/0:123"}`)
			return
		}

		_, _ = io.WriteString(w, g.body)
	})

	g.srv = httptest.NewServer(mux)
	t.Cleanup(g.srv.Close)

	return g
}

func (g *fakeGoogle) answer(status int, body string, header http.Header) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.status, g.body, g.header = status, body, header
}

// credentials is a service account's JSON key whose token endpoint is the fake's.
func (g *fakeGoogle) credentials(t *testing.T) []byte {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)

	b, err := json.Marshal(map[string]string{
		"type": "service_account", "project_id": "the-app", "private_key_id": "k1",
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		"client_email": "relay@the-app.iam.gserviceaccount.com", "token_uri": g.srv.URL + "/token",
	})
	require.NoError(t, err)

	return b
}

func TestFCM(t *testing.T) {
	t.Parallel()

	g := newFakeGoogle(t)

	fcm, err := relay.NewFCM(relay.FCMConfig{Credentials: g.credentials(t), Endpoint: g.srv.URL})
	require.NoError(t, err)

	t.Run("a high-priority data message, with an access token kept", func(t *testing.T) {
		name, err := fcm.Send(context.Background(), "tok-1", "c2VhbGVk", 10*time.Minute)
		require.NoError(t, err)
		assert.Equal(t, "projects/the-app/messages/0:123", name)

		_, err = fcm.Send(context.Background(), "tok-2", "c2VhbGVk", time.Hour)
		require.NoError(t, err)

		g.mu.Lock()
		defer g.mu.Unlock()

		assert.Equal(t, map[string]any{"message": map[string]any{
			"token": "tok-1",
			"data":  map[string]any{"p": "c2VhbGVk"},
			// Never a notification: the app decrypts before it shows anything.
			"android": map[string]any{"priority": "HIGH", "ttl": "600s"},
		}}, g.messages[0])
		assert.Equal(t, []string{"Bearer access-1", "Bearer access-1"}, g.auth)
		assert.Equal(t, int32(1), g.tokens.Load(), "one access token for both")
	})

	t.Run("what its errors mean", func(t *testing.T) {
		fcmError := func(status int, code, errorCode string, field string) string {
			detail := map[string]any{"@type": "type.googleapis.com/google.firebase.fcm.v1.FcmError", "errorCode": errorCode}
			details := []any{detail}

			if field != "" {
				details = append(details, map[string]any{
					"@type":           "type.googleapis.com/google.rpc.BadRequest",
					"fieldViolations": []any{map[string]any{"field": field, "description": "Invalid registration token"}},
				})
			}

			b, _ := json.Marshal(map[string]any{"error": map[string]any{"code": status, "message": "no", "status": code, "details": details}})

			return string(b)
		}

		for _, tt := range []struct {
			name            string
			status          int
			body            string
			header          http.Header
			gone, temporary bool
			wantRetryAfter  time.Duration
			wantCode        string
		}{
			{name: "unregistered", status: 404, body: fcmError(404, "NOT_FOUND", "UNREGISTERED", ""), gone: true, wantCode: "UNREGISTERED"},
			// Most likely the relay's key is of the wrong project: refused, but the token kept.
			{name: "another project's token", status: 403, body: fcmError(403, "PERMISSION_DENIED", "SENDER_ID_MISMATCH", ""), wantCode: "SENDER_ID_MISMATCH"},
			{name: "no token at all", status: 400, body: fcmError(400, "INVALID_ARGUMENT", "INVALID_ARGUMENT", "message.token"), gone: true, wantCode: "INVALID_ARGUMENT"},
			{name: "something else invalid", status: 400, body: fcmError(400, "INVALID_ARGUMENT", "INVALID_ARGUMENT", "message.android.ttl"), wantCode: "INVALID_ARGUMENT"},
			{name: "over quota", status: 429, body: fcmError(429, "RESOURCE_EXHAUSTED", "QUOTA_EXCEEDED", ""), header: http.Header{"Retry-After": {"30"}}, temporary: true, wantRetryAfter: 30 * time.Second, wantCode: "QUOTA_EXCEEDED"},
			{name: "down", status: 503, body: fcmError(503, "UNAVAILABLE", "UNAVAILABLE", ""), temporary: true, wantCode: "UNAVAILABLE"},
			{name: "the relay's credential refused", status: 401, body: `{"error":{"code":401,"status":"UNAUTHENTICATED"}}`, temporary: true, wantCode: "UNAUTHENTICATED"},
			{name: "not JSON", status: 502, body: "<html>bad gateway</html>", temporary: true, wantCode: "Bad Gateway"},
		} {
			g.answer(tt.status, tt.body, tt.header)

			_, err := fcm.Send(context.Background(), "tok", "c2VhbGVk", time.Hour)

			var sendErr *relay.SendError
			require.ErrorAs(t, err, &sendErr, tt.name)
			assert.Equal(t, tt.gone, sendErr.Gone, tt.name)
			assert.Equal(t, tt.temporary, sendErr.Temporary, tt.name)
			assert.Equal(t, tt.wantRetryAfter, sendErr.RetryAfter, tt.name)
			assert.Equal(t, tt.wantCode, sendErr.Code, tt.name)
		}
	})

	t.Run("a credential that is not a service account's", func(t *testing.T) {
		_, err := relay.NewFCM(relay.FCMConfig{Credentials: []byte(`{"type":"authorized_user"}`)})
		require.Error(t, err)
	})
}
