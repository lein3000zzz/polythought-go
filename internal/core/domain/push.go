package domain

import (
	"crypto/ecdh"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// PushKind is how a phone takes alerts: from Firebase Cloud Messaging, through the push
// relay, or from a UnifiedPush distributor, such as ntfy, straight.
type PushKind string

const (
	PushFCM         PushKind = "fcm"
	PushUnifiedPush PushKind = "unifiedpush"
)

func (k PushKind) Valid() bool {
	return k == PushFCM || k == PushUnifiedPush
}

// The most a push target's address may be: FCM tokens run to a few hundred characters,
// endpoints to a URL's length.
const maxPushAddress = 2048

// PushTarget is where one of a user's phones takes alerts, one for each signed-in device.
// Every alert is sealed to its key and auth secret, so whatever carries it reads nothing.
type PushTarget struct {
	DeviceID string
	UserID   UserID
	Kind     PushKind
	// Address is the FCM registration token, or the UnifiedPush endpoint, an http or
	// https URL.
	Address string
	// P256DH is the phone's public key, an uncompressed P-256 point of 65 octets; Auth its
	// auth secret, 16 octets.
	P256DH []byte
	Auth   []byte

	CreatedAt time.Time
	UpdatedAt time.Time
}

// ErrPushGone is a push target its service no longer knows: the app was removed, or its
// registration renewed. It is dropped.
var ErrPushGone = errors.New("the phone's push address is gone")

// PushLater is a push that failed for now: the relay or the endpoint was busy, down, or
// unreachable. It is tried again, after After where the far end said how long.
type PushLater struct {
	After time.Duration
	Err   error
}

func (e *PushLater) Error() string {
	return "push failed for now: " + e.Err.Error()
}

func (e *PushLater) Unwrap() error {
	return e.Err
}

// Validate checks a target as a phone gives it: a kind, an address of that kind, and a
// key and auth secret Web Push encryption can use.
func (t PushTarget) Validate() error {
	problems := ValidationError{Base: ErrInvalidInput}

	if strings.TrimSpace(t.DeviceID) == "" || len(t.DeviceID) > 128 {
		problems.Add(Problem{Param: "deviceId", Message: "is not a device"})
	}

	switch t.Kind {
	case PushFCM:
		if !fcmToken(t.Address) {
			problems.Add(Problem{Param: "address", Message: "is not an FCM registration token"})
		}
	case PushUnifiedPush:
		if err := PushEndpoint(t.Address); err != nil {
			problems.Add(Problem{Param: "address", Message: err.Error()})
		}
	default:
		problems.Add(Problem{Param: "kind", Message: fmt.Sprintf("%q is not one of fcm, unifiedpush", t.Kind)})
	}

	if _, err := ecdh.P256().NewPublicKey(t.P256DH); err != nil {
		problems.Add(Problem{Param: "p256dh", Message: "is not an uncompressed P-256 public key"})
	}

	if len(t.Auth) != 16 {
		problems.Add(Problem{Param: "auth", Message: "is not an auth secret of 16 octets"})
	}

	return problems.Err()
}

// fcmToken reports whether s looks like an FCM registration token: letters, digits, and
// : _ - only.
func fcmToken(s string) bool {
	if s == "" || len(s) > maxPushAddress {
		return false
	}

	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == ':', r == '_', r == '-':
		default:
			return false
		}
	}

	return true
}

// PushEndpoint checks a UnifiedPush endpoint: an http or https URL with a host, and no
// sign-in or fragment. Where it may point is the sender's to check, as it connects.
func PushEndpoint(s string) error {
	u, err := url.Parse(s)
	if err != nil || len(s) > maxPushAddress || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
		u.User != nil || u.Fragment != "" {
		return errors.New("is not an http or https endpoint")
	}

	return nil
}
