package webpush

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// b64 reads the RFC's base64url, its line breaks and spaces dropped.
func b64(t *testing.T, s string) []byte {
	t.Helper()

	b, err := base64.RawURLEncoding.DecodeString(strings.Join(strings.Fields(s), ""))
	require.NoError(t, err)

	return b
}

// The example of RFC 8291, section 5, with the intermediate values of its appendix A.
const (
	rfcPlaintext  = "When I grow up, I want to be a watermelon"
	rfcAuth       = "BTBZMqHH6r4Tts7J_aSIgg"
	rfcUAPrivate  = "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"
	rfcUAPublic   = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcx aOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	rfcASPrivate  = "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"
	rfcASPublic   = "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIg Dll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8"
	rfcSalt       = "DGv6ra1nlYgDCS1FRnbzlw"
	rfcECDH       = "kyrL1jIIOHEzg3sM2ZWRHDRB62YACZhhSlknJ672kSs"
	rfcIKM        = "S4lYMb_L0FxCeq0WhDx813KgSYqU26kOyzWUdsXYyrg"
	rfcCEK        = "oIhVW04MRdy2XN9CiKLxTg"
	rfcNonce      = "4h_95klXJ5E_qnoN"
	rfcHeader     = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z 9KsN6nGRTbVYI_c7VJSPQTBtkgcy27ml mlMoZIIgDll6e3vCYLocInmYWAmS6Tlz AC8wEqKK6PBru3jl7A8"
	rfcCiphertext = "8pfeW0KbunFT06SuDKoJH9Ql87S1QUrd irN6GcG7sFz1y1sqLgVi1VhjVkHsUoEs bI_0LpXMuGvnzQ"
	rfcBody       = `DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27ml
	                 mlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPT
	                 pK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN`
)

func rfcKeys(t *testing.T) (ua, as *ecdh.PrivateKey) {
	t.Helper()

	ua, err := ecdh.P256().NewPrivateKey(b64(t, rfcUAPrivate))
	require.NoError(t, err)

	as, err = ecdh.P256().NewPrivateKey(b64(t, rfcASPrivate))
	require.NoError(t, err)

	require.Equal(t, b64(t, rfcUAPublic), ua.PublicKey().Bytes(), "the receiver's public key")
	require.Equal(t, b64(t, rfcASPublic), as.PublicKey().Bytes(), "the sender's public key")

	return ua, as
}

func TestRFC8291Example(t *testing.T) {
	t.Parallel()

	ua, as := rfcKeys(t)

	t.Run("the intermediate values", func(t *testing.T) {
		t.Parallel()

		secret, err := as.ECDH(ua.PublicKey())
		require.NoError(t, err)
		assert.Equal(t, b64(t, rfcECDH), secret, "ecdh_secret")

		ikm, err := pushIKM(as, b64(t, rfcUAPublic), b64(t, rfcAuth))
		require.NoError(t, err)
		assert.Equal(t, b64(t, rfcIKM), ikm, "IKM")

		aead, nonce, err := contentKey(ikm, b64(t, rfcSalt))
		require.NoError(t, err)
		assert.Equal(t, b64(t, rfcNonce), nonce, "NONCE")

		// The CEK, through what it seals: the RFC's ciphertext of the padded plaintext.
		sealed := aead.Seal(nil, nonce, append([]byte(rfcPlaintext), 2), nil)
		assert.Equal(t, b64(t, rfcCiphertext), sealed, "ciphertext under the CEK")
		assert.Len(t, b64(t, rfcCEK), cekSize)
	})

	t.Run("the whole body", func(t *testing.T) {
		t.Parallel()

		body, err := encrypt([]byte(rfcPlaintext), b64(t, rfcUAPublic), b64(t, rfcAuth), as, b64(t, rfcSalt), 0)
		require.NoError(t, err)
		assert.Equal(t, b64(t, rfcBody), body)
		assert.Equal(t, b64(t, rfcHeader), body[:HeaderSize], "the 86-octet header")
		// The example's Content-Length says 145, but its body is 144 octets: an erratum.
		assert.Len(t, body, HeaderSize+len(rfcPlaintext)+1+tagSize)
	})

	t.Run("the receiver opens it", func(t *testing.T) {
		t.Parallel()

		plain, err := Decrypt(b64(t, rfcBody), ua, b64(t, rfcAuth))
		require.NoError(t, err)
		assert.Equal(t, rfcPlaintext, string(plain))
	})
}

// The examples of RFC 8188, section 3: the content coding alone, with its own input
// keying material.
func TestRFC8188Examples(t *testing.T) {
	t.Parallel()

	t.Run("one record", func(t *testing.T) {
		t.Parallel()

		ikm := b64(t, "yqdlZ-tYemfogSmv7Ws5PQ")
		body := b64(t, "I1BsxtFttlv3u_Oo94xnmwAAEAAA-NAVub2qFgBEuQKRapoZu-IxkIva3MEB1PD- ly8Thjg")

		plain, err := decryptContent(body, ikm)
		require.NoError(t, err)
		assert.Equal(t, "I am the walrus", string(plain))

		_, nonce, err := contentKey(ikm, body[:saltSize])
		require.NoError(t, err)
		assert.Equal(t, b64(t, "Bcs8gkIRKLI8GeI8"), nonce)
	})

	t.Run("two records, a key ID and padding", func(t *testing.T) {
		t.Parallel()

		body := b64(t, "uNCkWiNYzKTnBN9ji3-qWAAAABkCYTHOG8chz_gnvgOqdGYovxyjuqRyJFjEDyoF 1Fvkj6hQPdPHI51OEUKEpgz3SsLWIqS_uA")
		plain, err := decryptContent(body, b64(t, "BO3ZVPxUlnLORbVGMpbT1Q"))
		require.NoError(t, err)
		assert.Equal(t, "I am the walrus", string(plain))
	})
}

func TestEncrypt(t *testing.T) {
	t.Parallel()

	phone, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)

	auth := make([]byte, authSize)
	_, _ = rand.Read(auth)

	t.Run("a round trip, padded", func(t *testing.T) {
		t.Parallel()

		body, err := Encrypt([]byte(`{"title":"hello"}`), phone.PublicKey().Bytes(), auth, 100)
		require.NoError(t, err)
		assert.Len(t, body, Overhead+17+100)

		plain, err := Decrypt(body, phone, auth)
		require.NoError(t, err)
		assert.JSONEq(t, `{"title":"hello"}`, string(plain))
	})

	t.Run("a fresh key and salt each time", func(t *testing.T) {
		t.Parallel()

		a, err := Encrypt([]byte("same"), phone.PublicKey().Bytes(), auth, 0)
		require.NoError(t, err)
		b, err := Encrypt([]byte("same"), phone.PublicKey().Bytes(), auth, 0)
		require.NoError(t, err)
		assert.NotEqual(t, a[:saltSize], b[:saltSize], "the salt")
		assert.NotEqual(t, a[saltSize+5:HeaderSize], b[saltSize+5:HeaderSize], "the sender's key")
	})

	t.Run("the most one body holds, and no more", func(t *testing.T) {
		t.Parallel()

		body, err := Encrypt(bytes.Repeat([]byte("x"), MaxPlaintext), phone.PublicKey().Bytes(), auth, 0)
		require.NoError(t, err)
		assert.Len(t, body, 4096)

		_, err = Encrypt(bytes.Repeat([]byte("x"), MaxPlaintext-9), phone.PublicKey().Bytes(), auth, 10)
		require.ErrorIs(t, err, ErrTooLong)
	})

	t.Run("refuses a key or auth secret that is not one", func(t *testing.T) {
		t.Parallel()

		compressed := append([]byte{0x02}, phone.PublicKey().Bytes()[1:33]...)
		_, err := Encrypt([]byte("x"), compressed, auth, 0)
		require.ErrorIs(t, err, ErrBadKey)

		offCurve := bytes.Clone(phone.PublicKey().Bytes())
		offCurve[64] ^= 1
		_, err = Encrypt([]byte("x"), offCurve, auth, 0)
		require.ErrorIs(t, err, ErrBadKey)

		_, err = Encrypt([]byte("x"), phone.PublicKey().Bytes(), auth[:15], 0)
		require.ErrorIs(t, err, ErrBadAuth)
	})

	t.Run("another phone, another auth secret, or a changed octet, opens nothing", func(t *testing.T) {
		t.Parallel()

		body, err := Encrypt([]byte("secret"), phone.PublicKey().Bytes(), auth, 0)
		require.NoError(t, err)

		other, err := ecdh.P256().GenerateKey(rand.Reader)
		require.NoError(t, err)
		_, err = Decrypt(body, other, auth)
		require.ErrorIs(t, err, ErrBadMessage)

		otherAuth := bytes.Clone(auth)
		otherAuth[0] ^= 1
		_, err = Decrypt(body, phone, otherAuth)
		require.ErrorIs(t, err, ErrBadMessage)

		changed := bytes.Clone(body)
		changed[len(changed)-1] ^= 1
		_, err = Decrypt(changed, phone, auth)
		require.ErrorIs(t, err, ErrBadMessage)
	})
}
