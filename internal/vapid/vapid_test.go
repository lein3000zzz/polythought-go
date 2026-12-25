package vapid

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKeyIsKeptAndRead(t *testing.T) {
	t.Parallel()

	k, err := NewKey()
	require.NoError(t, err)

	// As the app's library takes it.
	assert.Regexp(t, regexp.MustCompile(`^[A-Za-z0-9_-]{87}$`), k.Public())
	assert.Len(t, k.String(), 43)

	for _, kept := range []string{k.String(), k.String() + "=", " " + k.String() + "\n"} {
		again, err := ParseKey(kept)
		require.NoError(t, err)
		assert.Equal(t, k.Public(), again.Public())
		assert.Equal(t, k.String(), again.String())
	}

	other, err := NewKey()
	require.NoError(t, err)
	assert.NotEqual(t, k.Public(), other.Public())
}

// The key pair of RFC 8291's appendix A, so a key made by another tool is read as it is there.
func TestKeyOfTheRFC(t *testing.T) {
	t.Parallel()

	k, err := ParseKey("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw")
	require.NoError(t, err)
	assert.Equal(t, "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8", k.Public())
}

func TestParseKeyRefuses(t *testing.T) {
	t.Parallel()

	for name, s := range map[string]string{
		"nothing":        "",
		"not base64url":  "not a key!",
		"too short":      base64.RawURLEncoding.EncodeToString(make([]byte, 31)),
		"zero":           base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
		"past the curve": base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("\xff", 32))),
	} {
		_, err := ParseKey(s)
		require.ErrorIs(t, err, errKey, name)
	}
}

func TestAuthorization(t *testing.T) {
	t.Parallel()

	k, err := NewKey()
	require.NoError(t, err)

	now := time.Unix(1_800_000_000, 0)

	for _, tc := range []struct{ endpoint, contact, claims string }{
		{"https://fcm.googleapis.com/fcm/send/a:b_c", "", `{"aud":"https://fcm.googleapis.com","exp":1800043200}`},
		{"https://NTFY.example:443/up?up=1", "https://example.com", `{"aud":"https://ntfy.example","exp":1800043200,"sub":"https://example.com"}`},
		{"http://10.0.0.2:8080/up", "", `{"aud":"http://10.0.0.2:8080","exp":1800043200}`},
		{"http://10.0.0.2:80/up", "", `{"aud":"http://10.0.0.2","exp":1800043200}`},
	} {
		got, err := k.Authorization(tc.endpoint, tc.contact, now)
		require.NoError(t, err)

		m := regexp.MustCompile(`^vapid t=([\w-]+)\.([\w-]+)\.([\w-]+), k=([\w-]+)$`).FindStringSubmatch(got)
		require.NotNil(t, m, got)
		assert.Equal(t, k.Public(), m[4])

		assert.JSONEq(t, `{"typ":"JWT","alg":"ES256"}`, decoded(t, m[1]))
		assert.JSONEq(t, tc.claims, decoded(t, m[2]))
		assert.True(t, json.Valid([]byte(decoded(t, m[2]))))

		// Verified with the public key as the header gives it, as a push service does.
		public, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), []byte(decoded(t, m[4])))
		require.NoError(t, err)

		sig := []byte(decoded(t, m[3]))
		require.Len(t, sig, 64)

		sum := sha256.Sum256([]byte(m[1] + "." + m[2]))
		assert.True(t, ecdsa.Verify(public, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])))
	}

	_, err = k.Authorization("not an endpoint", "", now)
	require.Error(t, err)
}

func decoded(t *testing.T, s string) string {
	t.Helper()

	b, err := base64.RawURLEncoding.DecodeString(s)
	require.NoError(t, err)

	return string(b)
}
