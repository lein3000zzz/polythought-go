package ports

import (
	"context"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// PushTargetRepository keeps where users' phones take alerts, one target for each device.
type PushTargetRepository interface {
	// PushTargets lists a user's targets, the oldest first.
	PushTargets(ctx context.Context, user domain.UserID) ([]domain.PushTarget, error)
	// SavePushTarget adds a device's target or replaces it. A device another user's
	// target names is domain.ErrNotFound.
	SavePushTarget(ctx context.Context, t domain.PushTarget) error
	// DeletePushTarget drops a device's target while its address is still address: one the
	// phone renewed since stays.
	DeletePushTarget(ctx context.Context, deviceID, address string) error
}

// PushSender seals an alert for one phone, to its key, and sends it to the phone's target.
// domain.ErrPushGone says the target is gone for good; a *domain.PushLater, that the send
// may work if tried again. Any other error is the send failing for good.
type PushSender interface {
	Push(ctx context.Context, t domain.PushTarget, plaintext []byte) error
}
