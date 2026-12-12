package pushrelay_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/pushrelay"
)

func TestSign(t *testing.T) {
	t.Parallel()

	key := bytes.Repeat([]byte{7}, 32)
	body := []byte(`{"token":"t","payload":"p"}`)

	sig := pushrelay.Sign(key, http.MethodPost, pushrelay.PathPush, "inst", "1700000000", "nonce", body)

	// What it signs, spelled out: the protocol's name, the request and its time, a line
	// each, then the body.
	m := hmac.New(sha256.New, key)
	m.Write([]byte("polythought-pushrelay-v1\nPOST /v1/push\ninst\n1700000000\nnonce\n"))
	m.Write(body)
	assert.Equal(t, base64.RawURLEncoding.EncodeToString(m.Sum(nil)), sig)

	assert.True(t, pushrelay.Verify(key, sig, http.MethodPost, pushrelay.PathPush, "inst", "1700000000", "nonce", body))

	for name, ok := range map[string]bool{
		"another key":   pushrelay.Verify(bytes.Repeat([]byte{8}, 32), sig, http.MethodPost, pushrelay.PathPush, "inst", "1700000000", "nonce", body),
		"another path":  pushrelay.Verify(key, sig, http.MethodPost, pushrelay.PathRegister, "inst", "1700000000", "nonce", body),
		"another time":  pushrelay.Verify(key, sig, http.MethodPost, pushrelay.PathPush, "inst", "1700000001", "nonce", body),
		"another nonce": pushrelay.Verify(key, sig, http.MethodPost, pushrelay.PathPush, "inst", "1700000000", "nonce2", body),
		"another body":  pushrelay.Verify(key, sig, http.MethodPost, pushrelay.PathPush, "inst", "1700000000", "nonce", append(body, ' ')),
		"not base64url": pushrelay.Verify(key, "+/"+sig, http.MethodPost, pushrelay.PathPush, "inst", "1700000000", "nonce", body),
		"cut short":     pushrelay.Verify(key, sig[:20], http.MethodPost, pushrelay.PathPush, "inst", "1700000000", "nonce", body),
	} {
		assert.False(t, ok, name)
	}

	assert.Equal(t, "1700000000", pushrelay.Timestamp(time.Unix(1700000000, 999)))
}

func TestSaved(t *testing.T) {
	t.Parallel()

	id := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 16))
	key := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32))

	saved := pushrelay.Saved{Relay: "https://push.example", Registration: pushrelay.Registration{InstallationID: id, Key: key}}

	got, err := pushrelay.ParseSaved(saved.String())
	require.NoError(t, err)
	assert.Equal(t, saved, got)

	for name, raw := range map[string]string{
		"not JSON":    "nope",
		"no relay":    `{"installationId":"` + id + `","key":"` + key + `"}`,
		"ftp":         `{"relay":"ftp://x","installationId":"` + id + `","key":"` + key + `"}`,
		"a short key": `{"relay":"https://x","installationId":"` + id + `","key":"abc"}`,
		"no ID":       `{"relay":"https://x","key":"` + key + `"}`,
	} {
		_, err := pushrelay.ParseSaved(raw)
		assert.Error(t, err, name)
	}
}

func TestRetryAfter(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 30*time.Second, pushrelay.RetryAfter("30"))
	assert.Zero(t, pushrelay.RetryAfter(""))
	assert.Zero(t, pushrelay.RetryAfter("soon"))
	assert.Zero(t, pushrelay.RetryAfter("-5"))
	assert.InDelta(t, time.Hour, pushrelay.RetryAfter(time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)), float64(2*time.Second))
}
