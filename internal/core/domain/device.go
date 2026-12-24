package domain

import (
	"errors"
	"time"
)

// A device is a phone signed in to an account through the companion app. It has rotating
// tokens of its own, which the REST API takes, and a signing key held in the phone's
// hardware keystore. A phone reads, and lowers risk, as its user; the few actions that
// raise risk it may take, it takes with a request that key signed.

type DeviceID string

// DevicePlatform is the system a device runs.
type DevicePlatform string

const (
	PlatformAndroid DevicePlatform = "android"
	PlatformIOS     DevicePlatform = "ios"
)

func (p DevicePlatform) Valid() bool { return p == PlatformAndroid || p == PlatformIOS }

// Device is a phone signed in to its user's account.
type Device struct {
	ID     DeviceID
	UserID UserID
	// Name is what the phone calls itself, such as "Pixel 9".
	Name     string
	Platform DevicePlatform
	// SigningKey is the device's ECDSA P-256 public key, SPKI DER in standard base64:
	// what its step-up signatures verify against.
	SigningKey string
	CreatedAt  time.Time
	// LastSeenAt is its last request, noted at most once a minute.
	LastSeenAt time.Time
	// RefreshedAt is when its tokens were last issued. It stays signed in while it
	// refreshes them within the instance's inactivity window.
	RefreshedAt time.Time
	RevokedAt   time.Time
	// Push is how it takes alerts, as it registered: empty while it takes none. Lists of
	// a user's devices give it; a device found alone does not.
	Push PushKind
}

func (d Device) Revoked() bool { return !d.RevokedAt.IsZero() }

// SignedIn says the device is still signed in at now: not revoked, and refreshed within
// idle.
func (d Device) SignedIn(now time.Time, idle time.Duration) bool {
	return !d.Revoked() && now.Before(d.RefreshedAt.Add(idle))
}

type DeviceTokenKind string

const (
	DeviceAccess  DeviceTokenKind = "access"
	DeviceRefresh DeviceTokenKind = "refresh"
)

// DeviceToken is a device's access or refresh token, as kept: by its hash.
type DeviceToken struct {
	DeviceID  DeviceID
	Kind      DeviceTokenKind
	CreatedAt time.Time
	ExpiresAt time.Time
	// UsedAt is when it was first used, the zero time until then.
	UsedAt time.Time
	// Parent is the hash of the refresh token it was given for; nil at sign-in.
	Parent []byte
	// Superseded marks a refresh token replaced before it was used: its phone never had it,
	// having asked again, so one shown is a copy.
	Superseded bool
}

var (
	// ErrDeviceLimit means the account has as many devices signed in as the instance
	// allows: one must be revoked first.
	ErrDeviceLimit = errors.New("this account has as many phones signed in as the server allows")
	// ErrInvalidPairingCode means a pairing code is wrong, used or expired.
	ErrInvalidPairingCode = errors.New("the pairing code is wrong, used or expired: make a new one in Settings, Devices")
	// ErrStepUpRequired means a phone asked for an action that raises risk without a
	// step-up signature: it signs the request with its key and sends it again.
	ErrStepUpRequired = errors.New("from a phone, this needs a step-up signature")
	// ErrStepUpInvalid means a step-up signature did not verify, or its nonce was used or
	// expired: the phone asks for a new nonce and signs again.
	ErrStepUpInvalid = errors.New("the step-up signature does not verify, or its nonce is used or expired")
	// ErrBrowserOnly means a phone asked for what is done only at a browser.
	ErrBrowserOnly = errors.New("not from a phone: only at a browser")
)
