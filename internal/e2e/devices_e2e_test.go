//go:build e2e

package e2e

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// phone is the companion app on a phone: its tokens, and the key in its keystore, here a
// software P-256 key.
type phone struct {
	t       *testing.T
	base    string
	origin  string // the server's, as the app reaches it
	token   string // access
	refresh string
	key     *ecdsa.PrivateKey
	client  *http.Client
}

// answer is what the API said: its status, its error's code, and its body.
type answer struct {
	status int
	code   string
	body   []byte
}

// call sends a request as the phone, signed with its key when signed says so.
func (p *phone) call(method, path, body string, signed bool) answer {
	p.t.Helper()

	req, err := http.NewRequest(method, p.base+path, strings.NewReader(body))
	require.NoError(p.t, err)
	req.Header.Set("Authorization", "Bearer "+p.token)

	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	if signed {
		nonce := p.challenge()
		req.Header.Set("Polythought-Nonce", nonce)
		req.Header.Set("Polythought-Signature", p.sign(p.origin, method, path, []byte(body), nonce))
	}

	return p.do(req)
}

func (p *phone) do(req *http.Request) answer {
	p.t.Helper()

	res, err := p.client.Do(req)
	require.NoError(p.t, err)

	defer func() { _ = res.Body.Close() }()

	var buf bytes.Buffer
	_, _ = buf.ReadFrom(res.Body)

	var out struct {
		Error struct{ Code string }
	}
	_ = json.Unmarshal(buf.Bytes(), &out)

	return answer{status: res.StatusCode, code: out.Error.Code, body: buf.Bytes()}
}

// challenge asks for a nonce to sign the next request with.
func (p *phone) challenge() string {
	p.t.Helper()

	a := p.call(http.MethodPost, "/api/v1/devices/challenge", "", false)
	require.Equal(p.t, http.StatusOK, a.status, string(a.body))

	var ch struct{ Nonce string }
	require.NoError(p.t, json.Unmarshal(a.body, &ch))

	return ch.Nonce
}

// sign signs a request to the server at origin in its canonical form, as the API's
// description gives it, byte for byte: six lines, the hash of the body in lower-case hex.
func (p *phone) sign(origin, method, path string, body []byte, nonce string) string {
	p.t.Helper()

	sum := sha256.Sum256(body)
	canonical := strings.Join([]string{"polythought-step-up-v1", origin, method, path, hex.EncodeToString(sum[:]), nonce}, "\n")
	digest := sha256.Sum256([]byte(canonical))

	sig, err := ecdsa.SignASN1(rand.Reader, p.key, digest[:])
	require.NoError(p.t, err)

	return base64.StdEncoding.EncodeToString(sig)
}

// pairPhone connects a phone to the browser's account by a pairing code, as the app does
// once it read the QR code.
func pairPhone(t *testing.T, b *browser) (*phone, string) {
	t.Helper()

	var pairing struct{ Code, Server, QR string }
	b.call(http.MethodPost, "/api/v1/me/devices/pairing", nil, http.StatusCreated, &pairing)
	require.Contains(t, pairing.QR, "polythought://pair?server=")

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	spki, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)

	body, err := json.Marshal(map[string]string{
		"code": pairing.Code, "name": "e2e phone", "platform": "android", "signingKey": base64.StdEncoding.EncodeToString(spki),
	})
	require.NoError(t, err)

	server, err := url.Parse(b.base)
	require.NoError(t, err)

	p := &phone{t: t, base: b.base, origin: server.Scheme + "://" + server.Host, key: key, client: &http.Client{Timeout: 10 * time.Second}}

	req, err := http.NewRequest(http.MethodPost, b.base+"/api/v1/devices/pair", bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	a := p.do(req)
	require.Equal(t, http.StatusOK, a.status, string(a.body))

	var tokens struct {
		AccessToken, RefreshToken string
		Device                    struct{ ID string }
	}
	require.NoError(t, json.Unmarshal(a.body, &tokens))
	require.True(t, strings.HasPrefix(tokens.AccessToken, "pd_"))

	p.token, p.refresh = tokens.AccessToken, tokens.RefreshToken

	return p, tokens.Device.ID
}

// A phone that lost the answer to a refresh asks again and stays signed in; once the new
// tokens were used, the old one shown again signs it out.
func TestPhoneRefreshesAgain(t *testing.T) {
	b := signIn(t, env("E2E_BASE_URL", "http://localhost:3100"))
	p, _ := pairPhone(t, b)
	first := p.refresh

	refresh := func() (int, string) {
		body, err := json.Marshal(map[string]string{"refreshToken": first})
		require.NoError(t, err)

		req, err := http.NewRequest(http.MethodPost, b.base+"/api/v1/devices/refresh", bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")

		a := p.do(req)

		var tokens struct{ AccessToken string }
		_ = json.Unmarshal(a.body, &tokens)

		return a.status, tokens.AccessToken
	}

	status, lost := refresh()
	require.Equal(t, http.StatusOK, status)

	status, got := refresh()
	require.Equal(t, http.StatusOK, status, "asked again")

	p.token = lost
	assert.Equal(t, http.StatusUnauthorized, p.call(http.MethodGet, "/api/v1/me", "", false).status, "replaced")

	p.token = got
	require.Equal(t, http.StatusOK, p.call(http.MethodGet, "/api/v1/me", "", false).status)

	status, _ = refresh()
	assert.Equal(t, http.StatusUnauthorized, status, "a copy")
	assert.Equal(t, http.StatusUnauthorized, p.call(http.MethodGet, "/api/v1/me", "", false).status, "signed out")
}

// A phone approves a held action only with a request signed by its key: unsigned, it is
// refused, never held; a signature used once is refused again; anything that raises risk
// beyond the four stays at a browser.
func TestPhoneApprovesHeldAction(t *testing.T) {
	base := env("E2E_BASE_URL", "http://localhost:3100")
	b := signIn(t, base)

	p, device := pairPhone(t, b)

	// The kill switch on, and a token with live asks for it off: that waits.
	b.call(http.MethodPut, "/api/v1/me/kill-switch", map[string]any{"on": true}, http.StatusOK, nil)
	defer b.call(http.MethodPut, "/api/v1/me/kill-switch", map[string]any{"on": false}, http.StatusOK, nil)

	var token struct{ Token string }
	b.call(http.MethodPost, "/api/v1/tokens", map[string]any{"name": "e2e phone live", "scopes": []string{"live"}}, http.StatusCreated, &token)

	held := func() string {
		t.Helper()

		req, err := http.NewRequest(http.MethodPut, base+"/api/v1/me/kill-switch", strings.NewReader(`{"on": false}`))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token.Token)
		req.Header.Set("Content-Type", "application/json")

		a := p.do(req)
		require.Equal(t, http.StatusConflict, a.status, string(a.body))
		require.Equal(t, "awaits_confirmation", a.code)

		var list struct {
			Confirmations []struct{ ID, Status string }
		}
		b.call(http.MethodGet, "/api/v1/me/confirmations", nil, http.StatusOK, &list)
		require.NotEmpty(t, list.Confirmations)
		require.Equal(t, "pending", list.Confirmations[0].Status)

		return list.Confirmations[0].ID
	}

	waiting := held()
	confirm := "/api/v1/me/confirmations/" + waiting + "/confirm"

	// The phone reads it, as the user.
	read := p.call(http.MethodGet, "/api/v1/me/confirmations", "", false)
	require.Equal(t, http.StatusOK, read.status)
	assert.Contains(t, string(read.body), waiting)

	// Unsigned: refused, and still waiting.
	unsigned := p.call(http.MethodPost, confirm, "", false)
	require.Equal(t, http.StatusForbidden, unsigned.status, string(unsigned.body))
	assert.Equal(t, "step_up_required", unsigned.code)

	// Signed for another request: refused.
	nonce := p.challenge()
	req, err := http.NewRequest(http.MethodPost, base+confirm, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Polythought-Nonce", nonce)
	req.Header.Set("Polythought-Signature", p.sign(p.origin, http.MethodPost, "/api/v1/me/confirmations/other/confirm", nil, nonce))

	wrong := p.do(req)
	require.Equal(t, http.StatusForbidden, wrong.status, string(wrong.body))
	assert.Equal(t, "step_up_invalid", wrong.code)

	// Signed for another server, one that handed this server's nonce out as its own:
	// refused.
	nonce = p.challenge()
	req, err = http.NewRequest(http.MethodPost, base+confirm, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Polythought-Nonce", nonce)
	req.Header.Set("Polythought-Signature", p.sign("https://other.example", http.MethodPost, confirm, nil, nonce))

	elsewhere := p.do(req)
	require.Equal(t, http.StatusForbidden, elsewhere.status, string(elsewhere.body))
	assert.Equal(t, "step_up_invalid", elsewhere.code)

	// Signed: confirmed, and carried out as the token asked.
	nonce = p.challenge()
	signature := p.sign(p.origin, http.MethodPost, confirm, nil, nonce)

	req, err = http.NewRequest(http.MethodPost, base+confirm, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Polythought-Nonce", nonce)
	req.Header.Set("Polythought-Signature", signature)

	ok := p.do(req)
	require.Equal(t, http.StatusOK, ok.status, string(ok.body))

	type confirmation struct{ ID, Status, DecidedVia string }

	var list struct{ Confirmations []confirmation }

	require.Eventually(t, func() bool {
		b.call(http.MethodGet, "/api/v1/me/confirmations", nil, http.StatusOK, &list)
		return list.Confirmations[0].Status == "done"
	}, 10*time.Second, 100*time.Millisecond)
	assert.Equal(t, confirmation{ID: waiting, Status: "done", DecidedVia: "phone"}, list.Confirmations[0])

	var me struct{ LiveStopped bool }
	b.call(http.MethodGet, "/api/v1/me", nil, http.StatusOK, &me)
	assert.False(t, me.LiveStopped, "off, as the token asked")

	// The same signature again, on the next held action: its nonce is burnt.
	b.call(http.MethodPut, "/api/v1/me/kill-switch", map[string]any{"on": true}, http.StatusOK, nil)
	next := held()

	req, err = http.NewRequest(http.MethodPost, base+"/api/v1/me/confirmations/"+next+"/confirm", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Polythought-Nonce", nonce)
	req.Header.Set("Polythought-Signature", signature)

	replayed := p.do(req)
	require.Equal(t, http.StatusForbidden, replayed.status, string(replayed.body))
	assert.Equal(t, "step_up_invalid", replayed.code)

	// Refusing lowers risk: no signature.
	refused := p.call(http.MethodPost, "/api/v1/me/confirmations/"+next+"/refuse", "", false)
	require.Equal(t, http.StatusOK, refused.status, string(refused.body))

	// The kill switch: on from the phone at once; off only signed.
	off := p.call(http.MethodPut, "/api/v1/me/kill-switch", `{"on":false}`, false)
	require.Equal(t, http.StatusForbidden, off.status, string(off.body))
	assert.Equal(t, "step_up_required", off.code)

	signedOff := p.call(http.MethodPut, "/api/v1/me/kill-switch", `{"on":false}`, true)
	require.Equal(t, http.StatusOK, signedOff.status, string(signedOff.body))

	b.call(http.MethodGet, "/api/v1/me", nil, http.StatusOK, &me)
	assert.False(t, me.LiveStopped)

	// What raises risk beyond the four stays at a browser, signed or not.
	for _, r := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/tokens", `{"name": "from a phone"}`},
		{http.MethodPost, "/api/v1/me/devices/pairing", ""},
		{http.MethodPut, "/api/v1/me/password", `{}`},
		{http.MethodGet, "/api/v1/admin/users", ""},
	} {
		a := p.call(r.method, r.path, r.body, false)
		assert.Equal(t, http.StatusForbidden, a.status, "%s %s", r.method, r.path)
		assert.Equal(t, "browser_only", a.code, "%s %s", r.method, r.path)
	}

	// Not at /mcp either.
	mcpReq, err := http.NewRequest(http.MethodPost, base+"/mcp", strings.NewReader(`{}`))
	require.NoError(t, err)
	mcpReq.Header.Set("Authorization", "Bearer "+p.token)
	assert.Equal(t, http.StatusUnauthorized, p.do(mcpReq).status)

	// Signed out at the browser, its token ends at once.
	b.call(http.MethodDelete, "/api/v1/me/devices/"+device, nil, http.StatusNoContent, nil)
	assert.Equal(t, http.StatusUnauthorized, p.call(http.MethodGet, "/api/v1/me/devices", "", false).status)
}
