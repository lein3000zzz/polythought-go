package httpapi_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/httpapi"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/notify"
	httpapimocks "github.com/lein3000zzz/polythought-go/internal/mocks/httpapi"
)

// pushTargets keeps phones' push targets in memory, for the notify service behind the API.
type pushTargets struct {
	mu  sync.Mutex
	all []domain.PushTarget
}

func (r *pushTargets) PushTargets(_ context.Context, user domain.UserID) ([]domain.PushTarget, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var out []domain.PushTarget

	for _, t := range r.all {
		if t.UserID == user {
			out = append(out, t)
		}
	}

	return out, nil
}

func (r *pushTargets) SavePushTarget(_ context.Context, t domain.PushTarget) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.all = slices.DeleteFunc(r.all, func(had domain.PushTarget) bool { return had.DeviceID == t.DeviceID })
	r.all = append(r.all, t)

	return nil
}

func (r *pushTargets) DeletePushTarget(_ context.Context, device domain.DeviceID, address string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.all = slices.DeleteFunc(r.all, func(t domain.PushTarget) bool { return t.DeviceID == device && t.Address == address })

	return nil
}

func (r *pushTargets) RemovePushTarget(_ context.Context, user domain.UserID, device domain.DeviceID) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.all = slices.DeleteFunc(r.all, func(t domain.PushTarget) bool { return t.DeviceID == device && t.UserID == user })

	return nil
}

func (r *pushTargets) list() []domain.PushTarget {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.all)
}

// pushed stands in for the sender: the phones it sent to.
type pushed struct {
	mu   sync.Mutex
	sent []domain.DeviceID
}

func (p *pushed) Push(_ context.Context, t domain.PushTarget, _ []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.sent = append(p.sent, t.DeviceID)

	return nil
}

func (p *pushed) PublicKey(context.Context) (string, error) {
	return "the-server-key", nil
}

// pushServer is the API with the notify service behind it, as it runs, and the auth
// service mocked: who may register a phone's alerts, and what is taken, are the service's
// and the API's together.
func pushServer(t *testing.T) (*httpapi.Server, *httpapimocks.MockAuthService, *pushTargets, *pushed) {
	t.Helper()

	targets, sender := &pushTargets{}, &pushed{}
	svc := notify.New(nil, nil, nil, publicURL, logging.Noop(), notify.WithPhone(notify.PhoneDeps{Targets: targets, Sender: sender}))
	authSvc := httpapimocks.NewMockAuthService(t)

	srv, err := httpapi.New(httpapi.Config{PublicURL: publicURL}, observability.NoopUtility(),
		httpapi.Services{Auth: authSvc, Notifications: svc})
	require.NoError(t, err)

	return srv, authSvc, targets, sender
}

// webPushKeys are a phone's key for alerts and its auth secret, as the app sends them.
func webPushKeys(t *testing.T) (p256dh, auth []byte) {
	t.Helper()

	key, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)

	auth = make([]byte, 16)
	_, _ = rand.Read(auth)

	return key.PublicKey().Bytes(), auth
}

func pushBody(t *testing.T, fields map[string]string) string {
	t.Helper()

	b, err := json.Marshal(fields)
	require.NoError(t, err)

	return string(b)
}

const fcmToken = "fGx1aB2cD3:APA91bHq_token-of-a-phone-0123456789"

func TestDevicePush(t *testing.T) {
	p256dh, secret := webPushKeys(t)
	key, auth := base64.RawURLEncoding.EncodeToString(p256dh), base64.URLEncoding.EncodeToString(secret) // padded too

	fcm := pushBody(t, map[string]string{"kind": "fcm", "token": fcmToken, "p256dh": key, "auth": auth})
	endpoint := "https://ntfy.example/upSecretPath?up=1"
	unifiedPush := pushBody(t, map[string]string{"kind": "unifiedpush", "endpoint": endpoint, "p256dh": key, "auth": auth})

	t.Run("a phone reads how to turn its alerts on, for itself alone", func(t *testing.T) {
		srv, authSvc, _, _ := pushServer(t)
		asPhone(authSvc)

		w := request{method: http.MethodGet, path: "/api/v1/me/devices/d-1/push", headers: phoneBearer}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.JSONEq(t, `{"enabled":true,"vapidPublicKey":"the-server-key"}`, w.Body.String())

		w = request{method: http.MethodGet, path: "/api/v1/me/devices/d-2/push", headers: phoneBearer}.do(t, srv)
		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	})

	t.Run("a phone registers its own, and replaces it", func(t *testing.T) {
		srv, authSvc, targets, _ := pushServer(t)
		asPhone(authSvc)

		w := request{method: http.MethodPut, path: "/api/v1/me/devices/d-1/push", body: fcm, headers: phoneBearer}.do(t, srv)
		require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

		got := targets.list()
		require.Len(t, got, 1)
		assert.Equal(t, domain.DeviceID("d-1"), got[0].DeviceID)
		assert.Equal(t, alice.ID, got[0].UserID)
		assert.Equal(t, domain.PushFCM, got[0].Kind)
		assert.Equal(t, fcmToken, got[0].Address)
		assert.Equal(t, p256dh, got[0].P256DH, "decoded")
		assert.Equal(t, secret, got[0].Auth, "decoded, padded or not")

		w = request{method: http.MethodPut, path: "/api/v1/me/devices/d-1/push", body: unifiedPush, headers: phoneBearer}.do(t, srv)
		require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())

		got = targets.list()
		require.Len(t, got, 1, "one for each phone")
		assert.Equal(t, domain.PushUnifiedPush, got[0].Kind)
		assert.Equal(t, endpoint, got[0].Address)
	})

	t.Run("a phone turns its own off, again and again", func(t *testing.T) {
		srv, authSvc, targets, _ := pushServer(t)
		asPhone(authSvc)
		targets.all = []domain.PushTarget{{DeviceID: "d-1", UserID: alice.ID, Kind: domain.PushFCM, Address: fcmToken}}

		for range 2 {
			w := request{method: http.MethodDelete, path: "/api/v1/me/devices/d-1/push", headers: phoneBearer}.do(t, srv)
			require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
			assert.Empty(t, targets.list())
		}
	})

	t.Run("never another phone's", func(t *testing.T) {
		srv, authSvc, targets, _ := pushServer(t)
		asPhone(authSvc)
		targets.all = []domain.PushTarget{{DeviceID: "d-2", UserID: alice.ID, Kind: domain.PushFCM, Address: fcmToken}}

		w := request{method: http.MethodPut, path: "/api/v1/me/devices/d-2/push", body: unifiedPush, headers: phoneBearer}.do(t, srv)
		require.Equal(t, http.StatusForbidden, w.Code)
		assert.Contains(t, w.Body.String(), `"code":"forbidden"`)

		w = request{method: http.MethodDelete, path: "/api/v1/me/devices/d-2/push", headers: phoneBearer}.do(t, srv)
		require.Equal(t, http.StatusForbidden, w.Code)

		w = request{method: http.MethodPost, path: "/api/v1/me/devices/d-2/push/test", headers: phoneBearer}.do(t, srv)
		require.Equal(t, http.StatusForbidden, w.Code)

		assert.Equal(t, domain.PushFCM, targets.list()[0].Kind, "left as it was")
	})

	t.Run("never at a browser, which sees it and sends a test", func(t *testing.T) {
		srv, authSvc, targets, sender := pushServer(t)
		withSession(authSvc, alice)
		targets.all = []domain.PushTarget{{DeviceID: "d-1", UserID: alice.ID, Kind: domain.PushFCM, Address: fcmToken}}

		w := request{method: http.MethodPut, path: "/api/v1/me/devices/d-1/push", body: unifiedPush, headers: cookie}.do(t, srv)
		require.Equal(t, http.StatusForbidden, w.Code)
		assert.Contains(t, w.Body.String(), "in the app")

		w = request{method: http.MethodDelete, path: "/api/v1/me/devices/d-1/push", headers: cookie}.do(t, srv)
		require.Equal(t, http.StatusForbidden, w.Code)
		assert.Len(t, targets.list(), 1)

		listed := paired
		listed.Push = domain.PushUnifiedPush
		authSvc.EXPECT().ListDevices(mock.Anything, mock.Anything).Return([]domain.Device{listed}, nil)

		w = request{method: http.MethodGet, path: "/api/v1/me/devices", headers: cookie}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code)
		assert.Contains(t, w.Body.String(), `"push":"unifiedpush"`)

		w = request{method: http.MethodPost, path: "/api/v1/me/devices/d-1/push/test", headers: cookie}.do(t, srv)
		require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
		assert.Equal(t, []domain.DeviceID{"d-1"}, sender.sent)
	})

	t.Run("a phone sends itself a test", func(t *testing.T) {
		srv, authSvc, targets, sender := pushServer(t)
		asPhone(authSvc)
		targets.all = []domain.PushTarget{{DeviceID: "d-1", UserID: alice.ID, Kind: domain.PushFCM, Address: fcmToken}}

		w := request{method: http.MethodPost, path: "/api/v1/me/devices/d-1/push/test", headers: phoneBearer}.do(t, srv)
		require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
		assert.Equal(t, []domain.DeviceID{"d-1"}, sender.sent)
	})

	t.Run("never with an API token", func(t *testing.T) {
		for _, r := range []request{
			{method: http.MethodPut, path: "/api/v1/me/devices/d-1/push", body: fcm},
			{method: http.MethodDelete, path: "/api/v1/me/devices/d-1/push"},
			{method: http.MethodPost, path: "/api/v1/me/devices/d-1/push/test"},
		} {
			srv, authSvc, targets, sender := pushServer(t)
			withToken(authSvc, alice)
			targets.all = []domain.PushTarget{{DeviceID: "d-1", UserID: alice.ID, Kind: domain.PushFCM, Address: fcmToken}}

			r.headers = bearer
			w := r.do(t, srv)
			assert.Equal(t, http.StatusForbidden, w.Code, "%s %s", r.method, r.path)
			assert.Len(t, targets.list(), 1, "%s %s", r.method, r.path)
			assert.Empty(t, sender.sent, "%s %s", r.method, r.path)
		}
	})

	t.Run("what a phone gives is checked, and an endpoint is never said back", func(t *testing.T) {
		compressed := append([]byte{2}, p256dh[1:33]...)

		for _, tc := range []struct {
			name   string
			fields map[string]string
			param  string
		}{
			{"another kind", map[string]string{"kind": "apns", "token": fcmToken, "p256dh": key, "auth": auth}, "kind"},
			{"no kind", map[string]string{"token": fcmToken, "p256dh": key, "auth": auth}, "kind"},
			{"no token", map[string]string{"kind": "fcm", "p256dh": key, "auth": auth}, "token"},
			{"a token too short", map[string]string{"kind": "fcm", "token": "tok-1", "p256dh": key, "auth": auth}, "token"},
			{"a token too long", map[string]string{"kind": "fcm", "token": strings.Repeat("a", 2049), "p256dh": key, "auth": auth}, "token"},
			{"a token with a space", map[string]string{"kind": "fcm", "token": fcmToken + " x", "p256dh": key, "auth": auth}, "token"},
			{"fcm with an endpoint", map[string]string{"kind": "fcm", "token": fcmToken, "endpoint": endpoint, "p256dh": key, "auth": auth}, "endpoint"},
			{"unifiedpush with a token", map[string]string{"kind": "unifiedpush", "token": fcmToken, "endpoint": endpoint, "p256dh": key, "auth": auth}, "token"},
			{"no endpoint", map[string]string{"kind": "unifiedpush", "p256dh": key, "auth": auth}, "endpoint"},
			{"an endpoint in http", map[string]string{"kind": "unifiedpush", "endpoint": "http://ntfy.example/upSecretPath", "p256dh": key, "auth": auth}, "endpoint"},
			{"an endpoint signing in", map[string]string{"kind": "unifiedpush", "endpoint": "https://me:pw@ntfy.example/upSecretPath", "p256dh": key, "auth": auth}, "endpoint"},
			{"an endpoint with no host", map[string]string{"kind": "unifiedpush", "endpoint": "https:///upSecretPath", "p256dh": key, "auth": auth}, "endpoint"},
			{"an endpoint too long", map[string]string{
				"kind": "unifiedpush", "endpoint": "https://ntfy.example/upSecretPath" + strings.Repeat("a", 2048), "p256dh": key, "auth": auth,
			}, "endpoint"},
			{"a key not base64url", map[string]string{"kind": "fcm", "token": fcmToken, "p256dh": "a+b/c", "auth": auth}, "p256dh"},
			{"a compressed key", map[string]string{
				"kind": "fcm", "token": fcmToken, "p256dh": base64.RawURLEncoding.EncodeToString(compressed), "auth": auth,
			}, "p256dh"},
			{"no key", map[string]string{"kind": "fcm", "token": fcmToken, "auth": auth}, "p256dh"},
			{"an auth secret not base64url", map[string]string{"kind": "fcm", "token": fcmToken, "p256dh": key, "auth": "@@"}, "auth"},
			{"a short auth secret", map[string]string{
				"kind": "fcm", "token": fcmToken, "p256dh": key, "auth": base64.RawURLEncoding.EncodeToString(secret[:8]),
			}, "auth"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv, authSvc, targets, _ := pushServer(t)
				asPhone(authSvc)

				w := request{method: http.MethodPut, path: "/api/v1/me/devices/d-1/push", body: pushBody(t, tc.fields), headers: phoneBearer}.do(t, srv)
				require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				assert.Contains(t, w.Body.String(), `"code":"invalid_input"`)
				assert.Contains(t, w.Body.String(), `"param":"`+tc.param+`"`)
				assert.NotContains(t, w.Body.String(), "upSecretPath")
				assert.Empty(t, targets.list())
			})
		}

		srv, authSvc, _, _ := pushServer(t)
		asPhone(authSvc)

		w := request{method: http.MethodPut, path: "/api/v1/me/devices/d-1/push", body: `{"kind": `, headers: phoneBearer}.do(t, srv)
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("listed with each phone's state, and never its address", func(t *testing.T) {
		srv, s := phoneServer(t)
		asPhone(s.auth)

		fcmPhone, upPhone := paired, paired
		fcmPhone.Push = domain.PushFCM
		upPhone.ID, upPhone.Push = "d-2", domain.PushUnifiedPush
		off := paired
		off.ID = "d-3"

		s.auth.EXPECT().ListDevices(mock.Anything, phoneOf).Return([]domain.Device{fcmPhone, upPhone, off}, nil)

		w := request{method: http.MethodGet, path: "/api/v1/me/devices", headers: phoneBearer}.do(t, srv)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())

		var list struct {
			Devices []map[string]any
		}
		require.NoError(t, json.NewDecoder(bytes.NewReader(w.Body.Bytes())).Decode(&list))
		require.Len(t, list.Devices, 3)
		assert.Equal(t, "fcm", list.Devices[0]["push"])
		assert.Equal(t, "unifiedpush", list.Devices[1]["push"])
		assert.Equal(t, "off", list.Devices[2]["push"])
		assert.Len(t, list.Devices[0], 7, "id, name, platform, createdAt, lastSeenAt, current, push: no address")
	})
}
