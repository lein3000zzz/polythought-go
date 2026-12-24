// Package pushrelay is the protocol of the push relay, and an instance's client for it.
// The relay (package relay, command pushrelay) forwards alerts for the Polythought app to
// Firebase Cloud Messaging, which only the holder of the app's Firebase credential may
// send through. Each alert comes sealed for its phone (RFC 8291), so the relay forwards
// only ciphertext.
//
// An instance registers once, getting an installation ID and a key, and signs every send
// with the key: HMAC-SHA256 over the request, its time and a nonce, so a send cannot be
// forged, replayed or kept to be sent later. The relay limits sends per installation, and
// registrations per address.
package pushrelay

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// The relay's paths: health is open, and metrics too unless a token is set or the relay
// is behind a proxy; registering is limited by address, and a push must be signed.
const (
	PathHealth   = "/healthz"
	PathMetrics  = "/metrics"
	PathRegister = "/v1/register"
	PathPush     = "/v1/push"
)

// The headers of a signed request.
const (
	HeaderInstallation = "X-Relay-Installation"
	HeaderTimestamp    = "X-Relay-Timestamp" // Unix seconds
	HeaderNonce        = "X-Relay-Nonce"     // 16 random octets, base64url
	HeaderSignature    = "X-Relay-Signature" // base64url
)

const (
	// MaxSkew is how far a signed request's time may be from the relay's, either way.
	MaxSkew = 5 * time.Minute

	// MaxPayload is the most a sealed alert may be: FCM carries at most 4096 octets of
	// data, and the alert goes in it as base64url.
	MaxPayload = 3000

	// MinPayload is the least: the aes128gcm header with a P-256 key as its key ID, the
	// padding delimiter and the tag.
	MinPayload = 86 + 1 + 16

	// MaxTTL is the longest FCM keeps a message for a phone that is off: 28 days.
	MaxTTL = 28 * 24 * time.Hour

	// The sizes, in octets, of an installation's ID and key, and of a nonce.
	IDSize    = 16
	KeySize   = 32
	NonceSize = 16

	signedName = "polythought-pushrelay-v1"
)

// Registration is an installation of Polythought registered with the relay: its ID and
// the key it signs with, base64url. The key is shown once.
type Registration struct {
	InstallationID string `json:"installationId"`
	Key            string `json:"key"`
}

// PushRequest sends one sealed alert to one phone: its FCM registration token, the
// alert's aes128gcm body in base64url, and how long FCM keeps it for a phone that is off,
// in seconds (0 for a day).
type PushRequest struct {
	Token   string `json:"token"`
	Payload string `json:"payload"`
	TTL     int    `json:"ttl,omitempty"`
}

// PushResponse is a push FCM took: its message's name there.
type PushResponse struct {
	MessageID string `json:"messageId,omitempty"`
}

// What the relay answers when it does not send, in ErrorBody's Error.
const (
	CodeBadRequest          = "bad_request"
	CodeUnknownInstallation = "unknown_installation" // register again
	CodeBadSignature        = "bad_signature"
	CodeStale               = "stale"    // the time is too far from the relay's
	CodeReplayed            = "replayed" // the nonce was used already
	CodeRateLimited         = "rate_limited"
	CodeTokenGone           = "token_gone" // FCM no longer knows the token: drop it
	CodeRejected            = "rejected"   // FCM refused the message for good
	CodeUnavailable         = "unavailable"
)

// ErrorBody is how the relay says why it did not send.
type ErrorBody struct {
	Error   string `json:"error"`
	Message string `json:"message,omitempty"`
}

// Sign is a request's signature, base64url: HMAC-SHA256 under the installation's key of
// the protocol's name, the method and the protocol's path (not the URL's, which a proxy
// may change), the installation, the time and the nonce, a line each, then the body.
// None of those but the body can hold a line break: the relay checks their form first.
func Sign(key []byte, method, path, installation, timestamp, nonce string, body []byte) string {
	return base64.RawURLEncoding.EncodeToString(mac(key, method, path, installation, timestamp, nonce, body))
}

// Verify reports whether signature is the request's, in constant time.
func Verify(key []byte, signature, method, path, installation, timestamp, nonce string, body []byte) bool {
	given, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil {
		return false
	}

	return hmac.Equal(given, mac(key, method, path, installation, timestamp, nonce, body))
}

func mac(key []byte, method, path, installation, timestamp, nonce string, body []byte) []byte {
	m := hmac.New(sha256.New, key)
	_, _ = m.Write([]byte(signedName + "\n" + method + " " + path + "\n" + installation + "\n" + timestamp + "\n" + nonce + "\n"))
	_, _ = m.Write(body)

	return m.Sum(nil)
}

// Timestamp is how a request says its time.
func Timestamp(t time.Time) string {
	return strconv.FormatInt(t.Unix(), 10)
}

// Encoded reports whether s is n octets in base64url, without padding.
func Encoded(s string, n int) bool {
	b, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && len(b) == n
}

// RetryAfter reads a Retry-After of seconds or an HTTP date: 0 when there is none.
func RetryAfter(v string) time.Duration {
	if v == "" {
		return 0
	}

	if s, err := strconv.Atoi(v); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}

	if t, err := http.ParseTime(v); err == nil {
		return max(0, time.Until(t))
	}

	return 0
}

// Saved is an instance's registration as it keeps it, with the relay it is for: one made
// for another relay is made again.
type Saved struct {
	Relay string `json:"relay"`
	Registration
}

// ParseSaved reads a saved registration.
func ParseSaved(s string) (Saved, error) {
	var saved Saved
	if err := json.Unmarshal([]byte(s), &saved); err != nil {
		return Saved{}, errors.New("is not a relay registration: JSON with relay, installationId and key")
	}

	if u, err := url.Parse(saved.Relay); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return Saved{}, errors.New("names no relay's http or https address")
	}

	if !Encoded(saved.InstallationID, IDSize) || !Encoded(saved.Key, KeySize) {
		return Saved{}, errors.New("has no installation ID and key as the relay gives them")
	}

	return saved, nil
}

// String is the registration as it is kept.
func (s Saved) String() string {
	b, _ := json.Marshal(s)
	return string(b)
}
