package notify

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
)

// A phone registers where it takes alerts itself, in the app, with its own token: never a
// browser, a token or another phone. At a browser the user sees which of their phones take
// alerts, and may send any of them a test alert.

var errNoPhones = fmt.Errorf("%w: this server sends no alerts to phones", domain.ErrNotFound)

// pushTest is a test alert's kind: not one a user switches on or off.
var pushTest = Kind{Key: "push_test"}

// PushSetup is what a phone needs to turn its alerts on: whether an admin lets them go to
// phones, and the server's public key, which it subscribes to its push service with.
type PushSetup struct {
	Enabled   bool
	PublicKey string
}

// PushSetup tells the phone id how to take alerts from this server. Only the phone itself
// asks: it subscribes again once the key is another than it subscribed with.
func (s *Service) PushSetup(ctx context.Context, p auth.Principal, id domain.DeviceID) (PushSetup, error) {
	if s.phone == nil {
		return PushSetup{}, errNoPhones
	}

	if err := itself(p, id); err != nil {
		return PushSetup{}, err
	}

	key, err := s.phone.deps.Sender.PublicKey(ctx)
	if err != nil {
		return PushSetup{}, err
	}

	return PushSetup{Enabled: s.PushOn(), PublicKey: key}, nil
}

// RegisterPush keeps where the phone id takes alerts, replacing what it registered before.
// Only the phone itself registers. Its target is kept while an admin has alerts to phones
// off too, for when they turn them on.
func (s *Service) RegisterPush(ctx context.Context, p auth.Principal, id domain.DeviceID, t domain.PushTarget) error {
	if s.phone == nil {
		return errNoPhones
	}

	if err := itself(p, id); err != nil {
		return err
	}

	now := s.now().UTC()
	t.DeviceID, t.UserID, t.CreatedAt, t.UpdatedAt = id, p.User.ID, now, now

	if err := t.Validate(); err != nil {
		return err
	}

	if err := s.phone.deps.Targets.SavePushTarget(ctx, t); err != nil {
		return err
	}

	s.log.Info(ctx, "Phone takes alerts", "user_id", p.User.ID, "device_id", id, "kind", t.Kind)

	return nil
}

// UnregisterPush stops alerts to the phone id. Only the phone itself does; a phone that
// takes none already is no error.
func (s *Service) UnregisterPush(ctx context.Context, p auth.Principal, id domain.DeviceID) error {
	if s.phone == nil {
		return errNoPhones
	}

	if err := itself(p, id); err != nil {
		return err
	}

	if err := s.phone.deps.Targets.RemovePushTarget(ctx, p.User.ID, id); err != nil {
		return err
	}

	s.log.Info(ctx, "Phone takes no alerts", "user_id", p.User.ID, "device_id", id)

	return nil
}

// itself is nil when p is the phone id.
func itself(p auth.Principal, id domain.DeviceID) error {
	if !p.FromPhone() || p.DeviceID != id {
		return fmt.Errorf("%w: a phone turns its own alerts on and off, in the app", domain.ErrForbidden)
	}

	return nil
}

// TestPush sends a test alert to one of the user's phones that takes alerts: at a browser
// to any of them, or from a phone to itself. It sends at once, never tried again, and says
// whether the phone's push service took it, so the user can tell where delivery stops. A
// phone takes a few at once, then one a minute (PhoneDeps.Tests).
func (s *Service) TestPush(ctx context.Context, p auth.Principal, id domain.DeviceID) error {
	if s.phone == nil {
		return errNoPhones
	}

	switch {
	case p.FromPhone() && p.DeviceID != id:
		return fmt.Errorf("%w: a phone sends a test alert to itself only; any phone is sent one at a browser, in Settings, Devices",
			domain.ErrForbidden)
	case !p.FromPhone() && !p.ViaSession():
		return fmt.Errorf("%w: a test alert is sent at a browser, or from the phone", domain.ErrForbidden)
	}

	targets, err := s.phone.deps.Targets.PushTargets(ctx, p.User.ID)
	if err != nil {
		return err
	}

	i := slices.IndexFunc(targets, func(t domain.PushTarget) bool { return t.DeviceID == id })
	if i < 0 {
		return fmt.Errorf("%w: no phone of yours takes alerts by this ID: alerts are turned on in the app", domain.ErrNotFound)
	}

	t := targets[i]

	if !s.PushOn() {
		return domain.ErrPushOff
	}

	if s.phone.deps.Tests != nil && !s.phone.deps.Tests.Allow(string(id)) {
		return fmt.Errorf("%w: a phone takes a few test alerts at once, then one a minute", domain.ErrRateLimited)
	}

	a := s.alert(pushTest, "Test alert", "Alerts reach this phone. Choose which in Settings, Notifications.", "")
	a.Account = p.User.Email

	err = s.phone.deps.Sender.Push(ctx, t, encodeAlert(a))

	var later *domain.PushLater

	switch {
	case err == nil:
		s.log.Info(ctx, "Test alert sent", "user_id", p.User.ID, "device_id", id, "kind", t.Kind)
		return nil
	case errors.Is(err, domain.ErrPushGone):
		// As a send does: the app is gone from the phone, or its address renewed.
		if err := s.phone.deps.Targets.DeletePushTarget(ctx, t.DeviceID, t.Address); err != nil {
			s.log.Warn(ctx, "Gone phone not dropped", "device_id", id, logging.Err(err))
		}

		return fmt.Errorf("%w: its push service no longer knows the phone, so it takes no alerts until the app registers again",
			domain.ErrPushFailed)
	case errors.As(err, &later):
		s.log.Info(ctx, "Test alert not sent", "user_id", p.User.ID, "device_id", id, logging.Err(err))
		return fmt.Errorf("%w: its push service is busy or out of reach, so try again in a while: %v", //nolint:errorlint // the cause is only said
			domain.ErrPushFailed, later.Err)
	default:
		s.log.Info(ctx, "Test alert not sent", "user_id", p.User.ID, "device_id", id, logging.Err(err))
		return fmt.Errorf("%w: %v", domain.ErrPushFailed, err) //nolint:errorlint // the cause is only said
	}
}
