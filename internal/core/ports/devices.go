package ports

import (
	"context"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// DeviceRepository keeps the phones signed in to accounts, their tokens, pairing codes and
// step-up nonces. Tokens, codes and nonces are found by their SHA-256 hashes.
type DeviceRepository interface {
	// Create keeps a new device with its first tokens, while its user has fewer than
	// most devices signed in: not revoked, and refreshed since activeSince. Otherwise it
	// keeps nothing and says domain.ErrDeviceLimit. Racing sign-ins of one user are
	// counted one after the other.
	Create(ctx context.Context, d domain.Device, most int, activeSince time.Time, tokens []HashedDeviceToken) error
	// Get is a device; domain.ErrNotFound when there is none.
	Get(ctx context.Context, id domain.DeviceID) (domain.Device, error)
	// ForUser are the user's devices not revoked, the newest first, each with how it takes
	// alerts.
	ForUser(ctx context.Context, user domain.UserID) ([]domain.Device, error)
	// Revoke revokes one of the user's devices at at, and drops its tokens, nonces and push
	// target at once; domain.ErrNotFound when the user has no such device, or it is
	// revoked.
	Revoke(ctx context.Context, user domain.UserID, id domain.DeviceID, at time.Time) error
	// RevokeAll revokes every device of the user at at, as Revoke does each, drops the
	// user's pairing code, and says which devices it revoked. A Create of the user's that
	// is under way when it starts is revoked too.
	RevokeAll(ctx context.Context, user domain.UserID, at time.Time) ([]domain.DeviceID, error)
	// Touch notes the device was seen at at.
	Touch(ctx context.Context, id domain.DeviceID, at time.Time) error

	// Rotate keeps new tokens for a device that refreshed at at, and notes the refresh.
	Rotate(ctx context.Context, id domain.DeviceID, at time.Time, tokens []HashedDeviceToken) error
	// TakeRefresh marks a refresh token used at at and gives it as it was, used before or
	// not; domain.ErrNotFound when there is none. Within a transaction, the mark is undone
	// when it rolls back.
	TakeRefresh(ctx context.Context, hash []byte, at time.Time) (domain.DeviceToken, error)
	// Repeat makes way for a used refresh token to be answered again: it drops the access
	// tokens given for it and marks the refresh tokens superseded. It does nothing and says
	// false when any of them was used, or none is known. It is called after TakeRefresh, in
	// its transaction.
	Repeat(ctx context.Context, hash []byte) (bool, error)
	// Access is the access token of hash, its first use noted at at; domain.ErrNotFound
	// when there is none.
	Access(ctx context.Context, hash []byte, at time.Time) (domain.DeviceToken, error)

	// SavePairing keeps a pairing code for the user until expires, replacing their last.
	SavePairing(ctx context.Context, user domain.UserID, hash []byte, expires time.Time) error
	// TakePairing uses a pairing code: it removes it and says whose it is;
	// domain.ErrNotFound when there is none, or it expired by now.
	TakePairing(ctx context.Context, hash []byte, now time.Time) (domain.UserID, error)

	// SaveNonce keeps a step-up nonce for the device until expires.
	SaveNonce(ctx context.Context, id domain.DeviceID, hash []byte, expires time.Time) error
	// TakeNonce uses one of the device's nonces: it removes it, and says
	// domain.ErrNotFound when the device has none of hash, or it expired by now.
	TakeNonce(ctx context.Context, id domain.DeviceID, hash []byte, now time.Time) error

	// Prune removes the tokens, pairing codes and nonces expired by now, the refresh
	// tokens used before before, and the devices revoked, or last refreshed, before
	// before.
	Prune(ctx context.Context, now, before time.Time) (int64, error)
}

// HashedDeviceToken is a device token to keep, by its hash.
type HashedDeviceToken struct {
	Hash  []byte
	Token domain.DeviceToken
}
