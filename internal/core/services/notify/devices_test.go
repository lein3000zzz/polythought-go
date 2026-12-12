package notify_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

func TestDeviceSignedIn(t *testing.T) {
	phone := domain.Device{
		ID: "d-1", UserID: "alice", Name: "Pixel 9", Platform: domain.PlatformAndroid,
		CreatedAt: time.Date(2026, 12, 12, 9, 30, 0, 0, time.UTC),
	}

	t.Run("on Telegram and by mail, at once", func(t *testing.T) {
		s, d := newService(t, "https://poly.example")

		s.DeviceSignedIn("alice", phone)
		settle(t, d, 1)

		want := "📱 A new phone signed in to your account: Pixel 9 (Android), on 12 December 2026 at 09:30 (UTC). " +
			"If it was not you, sign it out in Settings, Devices, and change your password."
		assert.Equal(t, want, d.messenger.sent[0].HTML)
		assert.Equal(t, "https://poly.example/settings/devices", d.messenger.sent[0].Buttons[0][0].URL)

		require.Eventually(t, func() bool { return len(d.mail.mails()) == 1 }, time.Second, time.Millisecond)
		mail := d.mail.mails()[0]
		assert.Equal(t, "A new phone signed in: Pixel 9 (Android)", mail.Subject)
		assert.Equal(t, "https://poly.example/settings/devices", mail.LinkURL)
	})

	t.Run("not when the user turned it off", func(t *testing.T) {
		s, d := newService(t, "https://poly.example")
		require.NoError(t, d.prefs.SetPref(context.Background(), "alice", "device_signed_in", false))
		require.NoError(t, d.prefs.SetPref(context.Background(), "alice", "device_signed_in.email", false))

		s.DeviceSignedIn("alice", phone)
		settle(t, d, 0)
		assert.Empty(t, d.mail.mails())
	})
}
