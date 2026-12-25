// Package vapid signs Web Push requests as RFC 8292 says (VAPID): the server has one P-256
// key, a phone subscribes to its push service with the public half, and the service takes
// pushes for that subscription only from who holds the private half. It is what lets a
// server push through Google's service with no Firebase project of its own.
package vapid

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"strings"
	"time"
)

// lifetime is how long a token is good for: a push service takes 24 hours at most, and the
// clocks may differ.
const lifetime = 12 * time.Hour

var errKey = errors.New("is not a VAPID private key: 32 octets of a P-256 key in base64url")

// header is the token's, the same for each.
var header = encode([]byte(`{"typ":"JWT","alg":"ES256"}`))

// Key is a server's VAPID key.
type Key struct {
	private *ecdsa.PrivateKey
	public  string
}

// NewKey makes a key.
func NewKey() (Key, error) {
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Key{}, fmt.Errorf("vapid: %w", err)
	}

	return keyOf(private)
}

// ParseKey reads a private key as String writes it, which is how Web Push tools do too.
func ParseKey(s string) (Key, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(strings.TrimSpace(s), "="))
	if err != nil {
		return Key{}, errKey
	}

	private, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	if err != nil {
		return Key{}, errKey
	}

	return keyOf(private)
}

func keyOf(private *ecdsa.PrivateKey) (Key, error) {
	public, err := private.PublicKey.Bytes()
	if err != nil {
		return Key{}, fmt.Errorf("vapid: %w", err)
	}

	return Key{private: private, public: encode(public)}, nil
}

// String is the private key, a secret, as it is kept: 32 octets in base64url.
func (k Key) String() string {
	raw, err := k.private.Bytes()
	if err != nil {
		return "" // never, for a key of P-256
	}

	return encode(raw)
}

// Public is the public key a phone subscribes with: an uncompressed point in base64url, 87
// characters.
func (k Key) Public() string {
	return k.public
}

// Authorization is the Authorization header of a push to endpoint, good for that push
// service alone and for 12 hours. contact is where the service's operator may turn about
// what is sent, an https or mailto URL; empty for none.
func (k Key) Authorization(endpoint, contact string, now time.Time) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return "", errors.New("vapid: the endpoint has no origin")
	}

	claims, err := json.Marshal(struct {
		Audience string `json:"aud"`
		Expires  int64  `json:"exp"`
		Subject  string `json:"sub,omitempty"`
	}{Audience: origin(u), Expires: now.Add(lifetime).Unix(), Subject: contact})
	if err != nil {
		return "", fmt.Errorf("vapid: %w", err)
	}

	signed := header + "." + encode(claims)
	sum := sha256.Sum256([]byte(signed))

	r, s, err := ecdsa.Sign(rand.Reader, k.private, sum[:])
	if err != nil {
		return "", fmt.Errorf("vapid: %w", err)
	}

	return "vapid t=" + signed + "." + encode(join(r, s)) + ", k=" + k.public, nil
}

// origin is a URL's origin as RFC 6454 writes it: in lower case, its port only where it is
// not the scheme's own.
func origin(u *url.URL) string {
	scheme, host := strings.ToLower(u.Scheme), strings.ToLower(u.Host)

	switch scheme {
	case "https":
		host = strings.TrimSuffix(host, ":443")
	case "http":
		host = strings.TrimSuffix(host, ":80")
	}

	return scheme + "://" + host
}

// join writes a signature as JWTs carry it (RFC 7518, 3.4): r then s, 32 octets each.
func join(r, s *big.Int) []byte {
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])

	return sig
}

func encode(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}
