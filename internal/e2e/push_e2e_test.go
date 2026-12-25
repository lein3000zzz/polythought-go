//go:build e2e

package e2e

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A phone registers itself for alerts by UnifiedPush: the device list says so, at the
// browser and on the phone, never showing the endpoint, and revoking the phone drops its
// target. Nothing is sent to the endpoint, which need not answer.
func TestPhoneRegistersForPush(t *testing.T) {
	base := env("E2E_BASE_URL", "http://localhost:3100")
	b := signIn(t, base)

	p, device := pairPhone(t, b)
	revoked := false

	defer func() {
		if !revoked {
			b.call(http.MethodDelete, "/api/v1/me/devices/"+device, nil, http.StatusNoContent, nil)
		}
	}()

	key, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)

	secret := make([]byte, 16)
	_, _ = rand.Read(secret)

	random := make([]byte, 12)
	_, _ = rand.Read(random)

	endpoint := "https://push.example.com/up/e2e" + base64.RawURLEncoding.EncodeToString(random)
	target := map[string]string{
		"kind": "unifiedpush", "endpoint": endpoint,
		"p256dh": base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), "auth": base64.RawURLEncoding.EncodeToString(secret),
	}

	body, err := json.Marshal(target)
	require.NoError(t, err)

	push := "/api/v1/me/devices/" + device + "/push"

	type listed struct {
		Devices []struct{ ID, Push string }
	}

	pushOf := func(raw []byte) string {
		t.Helper()

		assert.NotContains(t, string(raw), endpoint, "the endpoint is never shown")

		var list listed
		require.NoError(t, json.Unmarshal(raw, &list))

		for _, d := range list.Devices {
			if d.ID == device {
				return d.Push
			}
		}

		return "not listed"
	}

	atBrowser := func() string {
		t.Helper()

		var raw json.RawMessage
		b.call(http.MethodGet, "/api/v1/me/devices", nil, http.StatusOK, &raw)

		return pushOf(raw)
	}

	onPhone := func() string {
		t.Helper()

		a := p.call(http.MethodGet, "/api/v1/me/devices", "", false)
		require.Equal(t, http.StatusOK, a.status, string(a.body))

		return pushOf(a.body)
	}

	assert.Equal(t, "off", atBrowser(), "off until the phone turns alerts on")

	// The phone reads the server's key, the same each time; a browser does not.
	type setup struct {
		Enabled        bool
		VAPIDPublicKey string
	}

	readSetup := func() (s setup) {
		t.Helper()

		a := p.call(http.MethodGet, push, "", false)
		require.Equal(t, http.StatusOK, a.status, string(a.body))
		require.NoError(t, json.Unmarshal(a.body, &s))

		return s
	}

	first := readSetup()
	assert.True(t, first.Enabled)
	assert.Len(t, first.VAPIDPublicKey, 87)
	assert.Equal(t, first, readSetup())
	b.call(http.MethodGet, push, nil, http.StatusForbidden, nil)

	// Never registered at a browser.
	b.call(http.MethodPut, push, target, http.StatusForbidden, nil)

	// The phone registers itself.
	a := p.call(http.MethodPut, push, string(body), false)
	require.Equal(t, http.StatusNoContent, a.status, string(a.body))
	assert.Equal(t, "unifiedpush", atBrowser())
	assert.Equal(t, "unifiedpush", onPhone())

	// What is not https is refused, and the target stays as it was.
	plain := map[string]string{"kind": "unifiedpush", "endpoint": "http://push.example.com/up/e2e", "p256dh": target["p256dh"], "auth": target["auth"]}
	plainBody, err := json.Marshal(plain)
	require.NoError(t, err)

	a = p.call(http.MethodPut, push, string(plainBody), false)
	require.Equal(t, http.StatusBadRequest, a.status, string(a.body))
	assert.Equal(t, "invalid_input", a.code)
	assert.Equal(t, "unifiedpush", atBrowser())

	// Off, and on again.
	a = p.call(http.MethodDelete, push, "", false)
	require.Equal(t, http.StatusNoContent, a.status, string(a.body))
	assert.Equal(t, "off", atBrowser())

	a = p.call(http.MethodPut, push, string(body), false)
	require.Equal(t, http.StatusNoContent, a.status, string(a.body))
	assert.Equal(t, "unifiedpush", atBrowser())

	// Revoked at the browser, the phone and its target go: no test alert finds it.
	b.call(http.MethodDelete, "/api/v1/me/devices/"+device, nil, http.StatusNoContent, nil)
	revoked = true

	assert.Equal(t, "not listed", atBrowser())
	b.call(http.MethodPost, push+"/test", nil, http.StatusNotFound, nil)
}
