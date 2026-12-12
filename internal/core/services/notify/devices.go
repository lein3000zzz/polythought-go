package notify

import (
	"context"
	"strings"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

const groupAccount = "Account"

var DeviceSignedIn = Kind{
	Key: "device_signed_in", Group: groupAccount,
	Label: "A new phone signs in",
	Description: "A phone signed in to your account with the companion app, by your password or a pairing code. " +
		"If it was not you, sign it out in Settings, Devices, and change your password.",
	Default: true, EmailDefault: true, PhoneDefault: true,
}

type newDevice struct {
	user   domain.UserID
	device domain.Device
}

// DeviceSignedIn queues telling a user a new phone signed in to their account. It never
// blocks: when the queue is full, it goes untold, the phone listed all the same.
func (s *Service) DeviceSignedIn(user domain.UserID, d domain.Device) {
	select {
	case s.devices <- newDevice{user: user, device: d}:
	default:
		s.log.Warn(context.Background(), "New phone notification dropped: too many at once", "user_id", user)
	}
}

func (s *Service) deviceSignedIn(ctx context.Context, n newDevice) {
	platform := map[domain.DevicePlatform]string{domain.PlatformAndroid: "Android", domain.PlatformIOS: "iOS"}[n.device.Platform]
	name := strings.TrimSpace(n.device.Name + " (" + platform + ")")

	said := "A new phone signed in to your account: " + name + ", on " + n.device.CreatedAt.UTC().Format("2 January 2006 at 15:04") +
		" (UTC). If it was not you, sign it out in Settings, Devices, and change your password."

	s.tell(ctx, n.user, DeviceSignedIn, "A new phone signed in: "+name, said, "Open Devices", s.publicURL+"/settings/devices", "📱 ")
}
