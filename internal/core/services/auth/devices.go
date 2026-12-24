package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// Phones sign in with the companion app as devices: by email and password, or by a code
// a browser shows. A device has tokens of its own: an access token ("pd_…") the REST API
// takes for an hour, and a refresh token ("pdr_…") that works once, rotated on every use.
// A refresh token used a second time means a copy is about: the device is revoked, and
// signs in again. A device stays signed in while it refreshes within DeviceIdleTTL.

const (
	deviceAccessPrefix  = "pd_"
	deviceRefreshPrefix = "pdr_"
	deviceAccessTTL     = time.Hour
	pairingTTL          = 10 * time.Minute
	maxDeviceName       = 64

	// deviceRefreshTTL bounds a refresh token at the longest window the setting allows.
	// The window in force decides when a phone is idle (Device.SignedIn), so a change to
	// it reaches every phone at once, a raise too.
	deviceRefreshTTL = 365 * 24 * time.Hour

	// repeatFor is how long after its first use a refresh token may be sent again by a
	// phone that never had the answer, as when it lost its connection.
	repeatFor = time.Minute
)

// DeviceNotifier tells a user a new phone signed in to their account. It must not block.
type DeviceNotifier interface {
	DeviceSignedIn(user domain.UserID, d domain.Device)
}

// WithDeviceNotifier tells users of each new phone signed in to their account.
func WithDeviceNotifier(n DeviceNotifier) Option {
	return func(s *Service) { s.devices = n }
}

// WithDeviceEnded tells f of each phone signed out by revoking it, to end what it left
// open, such as its event streams.
func WithDeviceEnded(f func(ctx context.Context, id domain.DeviceID)) Option {
	return func(s *Service) { s.deviceEnd = f }
}

// DeviceInput is what a phone says of itself as it signs in.
type DeviceInput struct {
	Name     string
	Platform domain.DevicePlatform
	// SigningKey is its ECDSA P-256 public key, SPKI DER in standard base64.
	SigningKey string
	IP         string
}

// DeviceLoginInput signs a phone in by the account's email and password.
type DeviceLoginInput struct {
	DeviceInput

	Email    string
	Password string
}

// PairInput signs a phone in by a pairing code a browser showed.
type PairInput struct {
	DeviceInput

	Code string
}

// DeviceTokens are a device and its tokens, which exist only here: they are kept hashed.
type DeviceTokens struct {
	Device  domain.Device
	Access  string
	Refresh string
	// ExpiresIn is how long the access token works.
	ExpiresIn time.Duration
}

// Pairing is a code that signs one phone in to the account that made it, once, until
// ExpiresAt.
type Pairing struct {
	Code      string
	ExpiresAt time.Time
}

var errNoDevices = fmt.Errorf("%w: phones cannot sign in to this server", domain.ErrNotFound)

// DeviceLogin signs a phone in by the account's email and password, by the rules and
// limits of signing in at a browser. It sets no cookie: the device's tokens are its own.
func (s *Service) DeviceLogin(ctx context.Context, in DeviceLoginInput) (DeviceTokens, error) {
	if s.repos.Devices == nil {
		return DeviceTokens{}, errNoDevices
	}

	if err := checkDevice(&in.DeviceInput); err != nil {
		return DeviceTokens{}, err
	}

	user, err := s.checkCredentials(ctx, in.Email, in.Password, in.IP)
	if err != nil {
		return DeviceTokens{}, err
	}

	return s.addDevice(ctx, user, in.DeviceInput, "password")
}

// CreatePairing makes a code that signs a phone in to the account, once, for 10 minutes;
// a new one replaces the last. Only at a browser: whoever has the code signs in as the
// user.
func (s *Service) CreatePairing(ctx context.Context, p Principal) (Pairing, error) {
	if s.repos.Devices == nil {
		return Pairing{}, errNoDevices
	}

	if !p.ViaSession() {
		return Pairing{}, fmt.Errorf("%w: a phone is paired at a browser, in Settings, Devices", domain.ErrForbidden)
	}

	code, err := newPairingCode()
	if err != nil {
		return Pairing{}, err
	}

	expires := s.now().Add(pairingTTL)

	if err := s.repos.Devices.SavePairing(ctx, p.User.ID, hashSecret(code), expires); err != nil {
		return Pairing{}, err
	}

	s.log.Info(ctx, "Pairing code made", "user_id", p.User.ID)

	return Pairing{Code: code, ExpiresAt: expires}, nil
}

// Pair signs a phone in by a pairing code, which it uses up once what the phone says of
// itself checks out: an expired code, or one the account's limit refuses, is used up too.
func (s *Service) Pair(ctx context.Context, in PairInput) (DeviceTokens, error) {
	if s.repos.Devices == nil {
		return DeviceTokens{}, errNoDevices
	}

	if !s.limiter.Allow("pair:ip:" + in.IP) {
		s.log.Warn(ctx, "Pairing rate limited", "ip", in.IP)
		return DeviceTokens{}, domain.ErrRateLimited
	}

	if err := checkDevice(&in.DeviceInput); err != nil {
		return DeviceTokens{}, err
	}

	code := normalizePairingCode(in.Code)
	if len(code) != pairingCodeLength {
		return DeviceTokens{}, domain.ErrInvalidPairingCode
	}

	id, err := s.repos.Devices.TakePairing(ctx, hashSecret(code), s.now())
	if errors.Is(err, domain.ErrNotFound) {
		s.log.Warn(ctx, "Pairing failed", "ip", in.IP)
		return DeviceTokens{}, domain.ErrInvalidPairingCode
	}

	if err != nil {
		return DeviceTokens{}, err
	}

	user, err := s.repos.Users.ByID(ctx, id)
	if err != nil {
		return DeviceTokens{}, err
	}

	if user.Disabled() {
		return DeviceTokens{}, domain.ErrUserDisabled
	}

	return s.addDevice(ctx, user, in.DeviceInput, "pairing code")
}

// addDevice keeps a new device for user, within the most they may have, and tells them.
func (s *Service) addDevice(ctx context.Context, user domain.User, in DeviceInput, how string) (DeviceTokens, error) {
	now, cfg := s.now(), s.config()

	d := domain.Device{
		ID: domain.DeviceID(newID()), UserID: user.ID, Name: in.Name, Platform: in.Platform, SigningKey: in.SigningKey,
		CreatedAt: now, LastSeenAt: now, RefreshedAt: now,
	}

	out, tokens, err := s.deviceTokens(d, now, nil)
	if err != nil {
		return DeviceTokens{}, err
	}

	err = s.repos.Devices.Create(ctx, d, cfg.MaxDevices, now.Add(-cfg.DeviceIdleTTL), tokens)
	if errors.Is(err, domain.ErrDeviceLimit) {
		s.log.Info(ctx, "Phone refused: as many signed in as allowed", "user_id", user.ID, "most", cfg.MaxDevices)

		return DeviceTokens{}, fmt.Errorf("%w (%d): sign one out first, at a browser in Settings, Devices, "+
			"or in the app on that phone", domain.ErrDeviceLimit, cfg.MaxDevices)
	}

	if err != nil {
		return DeviceTokens{}, err
	}

	s.log.Info(ctx, "Phone signed in", "user_id", user.ID, "device_id", d.ID, "platform", d.Platform, "by", how, "ip", in.IP)

	if s.devices != nil {
		s.devices.DeviceSignedIn(user.ID, d)
	}

	return out, nil
}

// deviceTokens makes a device's access and refresh tokens, issued at now, and what to keep
// of them.
func (s *Service) deviceTokens(d domain.Device, now time.Time, parent []byte) (DeviceTokens, []ports.HashedDeviceToken, error) {
	access, err := newSecret(deviceAccessPrefix)
	if err != nil {
		return DeviceTokens{}, nil, err
	}

	refresh, err := newSecret(deviceRefreshPrefix)
	if err != nil {
		return DeviceTokens{}, nil, err
	}

	kept := []ports.HashedDeviceToken{
		{Hash: hashSecret(access), Token: domain.DeviceToken{
			DeviceID: d.ID, Kind: domain.DeviceAccess, CreatedAt: now, ExpiresAt: now.Add(deviceAccessTTL), Parent: parent,
		}},
		{Hash: hashSecret(refresh), Token: domain.DeviceToken{
			DeviceID: d.ID, Kind: domain.DeviceRefresh, CreatedAt: now, ExpiresAt: now.Add(deviceRefreshTTL), Parent: parent,
		}},
	}

	return DeviceTokens{Device: d, Access: access, Refresh: refresh, ExpiresIn: deviceAccessTTL}, kept, nil
}

// RefreshDevice gives a phone new tokens for its refresh token, which works once: used a
// second time, one of the two uses was a copy, which cannot be told apart, and the phone
// is signed out.
//
// Taking the token and keeping the new ones are one transaction. A rotation that fails, or
// a phone that goes away before the commit, which ends ctx, leaves the token unused, so
// the phone's retry is not taken for a copy.
//
// Refreshes are limited by address, and by phone, each keeping rows for the window, so
// nobody fills the database by chaining them. A phone refreshes about once an hour.
func (s *Service) RefreshDevice(ctx context.Context, refresh, ip string) (DeviceTokens, error) {
	if s.repos.Devices == nil {
		return DeviceTokens{}, errNoDevices
	}

	if !s.limiter.Allow("device-refresh:ip:" + ip) {
		s.log.Warn(ctx, "Phone refresh rate limited", "ip", ip)
		return DeviceTokens{}, domain.ErrRateLimited
	}

	if !strings.HasPrefix(refresh, deviceRefreshPrefix) {
		return DeviceTokens{}, domain.ErrUnauthenticated
	}

	now, hash := s.now(), hashSecret(refresh)

	var (
		out    DeviceTokens
		copied domain.Device // the phone, when its token was used before
	)

	err := s.repos.Tx.WithinTx(ctx, func(ctx context.Context) error {
		old, err := s.repos.Devices.TakeRefresh(ctx, hash, now)
		if errors.Is(err, domain.ErrNotFound) {
			return domain.ErrUnauthenticated
		}

		if err != nil {
			return err
		}

		d, err := s.repos.Devices.Get(ctx, old.DeviceID)
		if errors.Is(err, domain.ErrNotFound) {
			return domain.ErrUnauthenticated
		}

		if err != nil {
			return err
		}

		again := !old.UsedAt.IsZero()

		if old.Superseded || again && now.Sub(old.UsedAt) > repeatFor {
			copied = d // signed out once this ends, as a failure here would undo it
			return nil
		}

		if !now.Before(old.ExpiresAt) || !d.SignedIn(now, s.config().DeviceIdleTTL) {
			return domain.ErrUnauthenticated
		}

		// Refused, the token is left unused, to try again with later.
		if !s.limiter.Allow("device-refresh:device:" + string(d.ID)) {
			s.log.Warn(ctx, "Phone refresh rate limited", "user_id", d.UserID, "device_id", d.ID)
			return domain.ErrRateLimited
		}

		if _, err := s.activeUser(ctx, d.UserID); err != nil {
			return err
		}

		// Sent again soon, by a phone that lost the answer: nobody has used the tokens it had,
		// and new ones replace them. Used, they are in other hands than the ones asking.
		if again {
			ok, err := s.repos.Devices.Repeat(ctx, hash)
			if err != nil {
				return err
			}

			if !ok {
				copied = d
				return nil
			}

			s.log.Info(ctx, "Phone asked for its tokens again", "user_id", d.UserID, "device_id", d.ID)
		}

		var tokens []ports.HashedDeviceToken

		out, tokens, err = s.deviceTokens(d, now, hash)
		if err != nil {
			return err
		}

		err = s.repos.Devices.Rotate(ctx, d.ID, now, tokens)
		if errors.Is(err, domain.ErrNotFound) {
			return domain.ErrUnauthenticated // revoked meanwhile
		}

		return err
	})
	if err != nil {
		return DeviceTokens{}, err
	}

	if copied.ID != "" {
		s.log.Warn(ctx, "Phone signed out: a refresh token used twice", "user_id", copied.UserID, "device_id", copied.ID)
		s.revokeDevice(ctx, copied.UserID, copied.ID)

		return DeviceTokens{}, fmt.Errorf("%w: the refresh token was used already, so the phone was signed out: sign in again",
			domain.ErrUnauthenticated)
	}

	out.Device.RefreshedAt, out.Device.LastSeenAt = now, now

	return out, nil
}

// AuthenticateDevice resolves a device's access token ("pd_…").
func (s *Service) AuthenticateDevice(ctx context.Context, token string) (Principal, error) {
	if s.repos.Devices == nil || !strings.HasPrefix(token, deviceAccessPrefix) {
		return Principal{}, domain.ErrUnauthenticated
	}

	t, err := s.repos.Devices.Access(ctx, hashSecret(token), s.now())
	if errors.Is(err, domain.ErrNotFound) {
		return Principal{}, domain.ErrUnauthenticated
	}

	if err != nil {
		return Principal{}, err
	}

	now, cfg := s.now(), s.config()

	if !now.Before(t.ExpiresAt) {
		return Principal{}, domain.ErrUnauthenticated
	}

	d, err := s.repos.Devices.Get(ctx, t.DeviceID)
	if errors.Is(err, domain.ErrNotFound) {
		return Principal{}, domain.ErrUnauthenticated
	}

	if err != nil {
		return Principal{}, err
	}

	if !d.SignedIn(now, cfg.DeviceIdleTTL) {
		return Principal{}, domain.ErrUnauthenticated
	}

	user, err := s.activeUser(ctx, d.UserID)
	if err != nil {
		return Principal{}, err
	}

	if now.Sub(d.LastSeenAt) >= cfg.TouchInterval {
		s.logIgnored(ctx, "Device touch failed", s.repos.Devices.Touch(ctx, d.ID, now), "device_id", d.ID)
	}

	return Principal{User: user, DeviceID: d.ID, DeviceName: d.Name}, nil
}

// ListDevices are the user's phones signed in, the newest first: at a browser, or on one
// of them.
func (s *Service) ListDevices(ctx context.Context, p Principal) ([]domain.Device, error) {
	if s.repos.Devices == nil {
		return nil, nil
	}

	if !p.ViaSession() && !p.FromPhone() {
		return nil, fmt.Errorf("%w: phones are listed at a browser, or on one of them", domain.ErrForbidden)
	}

	all, err := s.repos.Devices.ForUser(ctx, p.User.ID)
	if err != nil {
		return nil, err
	}

	now, idle := s.now(), s.config().DeviceIdleTTL
	out := make([]domain.Device, 0, len(all))

	for _, d := range all {
		if d.SignedIn(now, idle) {
			out = append(out, d)
		}
	}

	return out, nil
}

// RevokeDevice signs a phone out, its tokens ending at once: any of the user's at a
// browser, and a phone itself, as it signs out.
func (s *Service) RevokeDevice(ctx context.Context, p Principal, id domain.DeviceID) error {
	if s.repos.Devices == nil {
		return domain.ErrNotFound
	}

	if !p.ViaSession() && (!p.FromPhone() || p.DeviceID != id) {
		return fmt.Errorf("%w: a phone signs only itself out; others are signed out at a browser, in Settings, Devices",
			domain.ErrForbidden)
	}

	if err := s.repos.Devices.Revoke(ctx, p.User.ID, id, s.now()); err != nil {
		return err
	}

	s.log.Info(ctx, "Phone signed out", "user_id", p.User.ID, "device_id", id, "by_itself", p.FromPhone())
	s.deviceEnded(ctx, id)

	return nil
}

// revokeDevice signs a phone out for the server, logging what failed.
func (s *Service) revokeDevice(ctx context.Context, user domain.UserID, id domain.DeviceID) {
	err := s.repos.Devices.Revoke(ctx, user, id, s.now())
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		s.log.Warn(ctx, "Phone not signed out", "device_id", id, logging.Err(err))
		return
	}

	s.deviceEnded(ctx, id)
}

// revokeAllDevices signs every phone of the user out, and drops the pairing code they have
// out: their password changed, or an admin disabled them. A code made before must not sign
// a phone in after.
func (s *Service) revokeAllDevices(ctx context.Context, user domain.UserID) error {
	if s.repos.Devices == nil {
		return nil
	}

	ids, err := s.repos.Devices.RevokeAll(ctx, user, s.now())
	if err != nil {
		return err
	}

	for _, id := range ids {
		s.deviceEnded(ctx, id)
	}

	return nil
}

func (s *Service) deviceEnded(ctx context.Context, id domain.DeviceID) {
	if s.deviceEnd != nil {
		s.deviceEnd(ctx, id)
	}
}

// PruneDevices removes the device tokens, pairing codes and nonces that ended, and the
// phones signed out or idle past the window, a while after, with the refresh tokens used
// that long ago; run it periodically.
func (s *Service) PruneDevices(ctx context.Context) (int64, error) {
	if s.repos.Devices == nil {
		return 0, nil
	}

	now := s.now()

	return s.repos.Devices.Prune(ctx, now, now.Add(-s.config().DeviceIdleTTL-deviceKeep))
}

// deviceKeep is how long a phone signed out stays kept, past its window.
const deviceKeep = 7 * 24 * time.Hour

// checkDevice checks what a phone says of itself, trimming its name.
func checkDevice(in *DeviceInput) error {
	in.Name = strings.TrimSpace(in.Name)

	switch {
	case in.Name == "":
		return fmt.Errorf("%w: the phone's name is empty", domain.ErrInvalidInput)
	case utf8.RuneCountInString(in.Name) > maxDeviceName:
		return fmt.Errorf("%w: the phone's name is longer than %d characters", domain.ErrInvalidInput, maxDeviceName)
	case strings.IndexFunc(in.Name, unicode.IsControl) >= 0 || !utf8.ValidString(in.Name):
		return fmt.Errorf("%w: the phone's name has characters that cannot be shown", domain.ErrInvalidInput)
	case !in.Platform.Valid():
		return fmt.Errorf("%w: the platform is android or ios, not %q", domain.ErrInvalidInput, in.Platform)
	}

	_, err := ParseSigningKey(in.SigningKey)

	return err
}

// maxSigningKey bounds a signing key as given: a P-256 key in SPKI DER is 91 bytes.
const maxSigningKey = 512

// ParseSigningKey reads a device's signing key: an ECDSA public key on P-256, SPKI DER in
// standard base64, as Android's keystore gives it (PublicKey.getEncoded()).
func ParseSigningKey(raw string) (*ecdsa.PublicKey, error) {
	if raw == "" || len(raw) > maxSigningKey {
		return nil, fmt.Errorf("%w: the signing key is an ECDSA P-256 public key, SPKI DER in standard base64", domain.ErrInvalidInput)
	}

	der, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: the signing key is not standard base64", domain.ErrInvalidInput)
	}

	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fmt.Errorf("%w: the signing key is not an SPKI public key", domain.ErrInvalidInput)
	}

	key, ok := pub.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, fmt.Errorf("%w: the signing key is not an ECDSA key on P-256", domain.ErrInvalidInput)
	}

	return key, nil
}

// A pairing code is typed on a phone when its camera cannot read the QR code: 12
// characters of Crockford's base32, 60 bits, with no letters that look like digits.
const (
	pairingAlphabet   = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	pairingCodeLength = 12
)

func newPairingCode() (string, error) {
	b := make([]byte, pairingCodeLength)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("auth: random: %w", err)
	}

	for i := range b {
		b[i] = pairingAlphabet[b[i]&31] // 256 is a multiple of 32: uniform
	}

	return string(b), nil
}

// normalizePairingCode reads a code as typed: any case, with spaces or dashes, the
// letters O, I and L as the digits they look like.
func normalizePairingCode(code string) string {
	var b strings.Builder

	for _, r := range strings.ToUpper(code) {
		switch r {
		case ' ', '-':
			continue
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}

		b.WriteRune(r)
	}

	return b.String()
}
