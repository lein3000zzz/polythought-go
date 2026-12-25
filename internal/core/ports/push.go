package ports

import (
	"context"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// PushTargetRepository keeps where users' phones take alerts, one target for each device.
// A target goes with its device: when the device is revoked, or removed.
type PushTargetRepository interface {
	// PushTargets lists a user's targets, the oldest first.
	PushTargets(ctx context.Context, user domain.UserID) ([]domain.PushTarget, error)
	// SavePushTarget adds a device's target or replaces it. A device that is not the
	// target's user's, or is revoked, is domain.ErrNotFound. A revocation racing the save
	// drops the target all the same.
	SavePushTarget(ctx context.Context, t domain.PushTarget) error
	// DeletePushTarget drops a device's target while its address is still address: one the
	// phone renewed since stays.
	DeletePushTarget(ctx context.Context, device domain.DeviceID, address string) error
	// RemovePushTarget drops the user's device's target, whatever its address; none is no
	// error.
	RemovePushTarget(ctx context.Context, user domain.UserID, device domain.DeviceID) error
}

// PushSender seals an alert for one phone, to its key, and sends it to the phone's target.
// domain.ErrPushGone says the target is gone for good; a *domain.PushLater, that the send
// may work if tried again. Any other error is the send failing for good.
type PushSender interface {
	Push(ctx context.Context, t domain.PushTarget, plaintext []byte) error
	// PublicKey is the server's VAPID public key, in base64url: a phone subscribes to its
	// push service with it, and the service then takes pushes from this server alone.
	PublicKey(ctx context.Context) (string, error)
}
