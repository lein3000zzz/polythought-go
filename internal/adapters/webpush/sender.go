package webpush

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/lein3000zzz/the-watchers/pkg/observability/metrics/redkit"

	"github.com/lein3000zzz/polythought-go/internal/adapters/webhook"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/pushrelay"
	"github.com/lein3000zzz/polythought-go/internal/vapid"
)

const (
	defaultTTL = 24 * time.Hour
	// relayTimeout is how long the relay may take, which waits for FCM;
	// endpointTimeout, a UnifiedPush endpoint, an address a phone gave, which may never
	// answer.
	relayTimeout    = 15 * time.Second
	endpointTimeout = 5 * time.Second
	maxAnswer       = 64 << 10
	// padTo rounds what a message carries up to a multiple of it, so its length says
	// little of the alert.
	padTo = 256

	opRelay    = "push.relay"
	opEndpoint = "push.endpoint"
)

var _ ports.PushSender = (*Sender)(nil)

// errRedirected is an endpoint or relay answering with a redirect, never followed: a
// push goes where the phone or the admin said, or nowhere.
var errRedirected = errors.New("answered with a redirect, which a push does not follow")

// Config is how the sender reaches phones. Each is read as it sends, so a change applies
// at once.
type Config struct {
	// RelayURL is the push relay's address, for FCM targets.
	RelayURL func() string
	// Registration is this instance's registration with the relay as it is kept, empty for
	// none; Save keeps a new one, or none.
	Registration func() string
	Save         func(ctx context.Context, saved string) error
	// Key is this server's VAPID private key as it is kept, empty for none yet; SaveKey keeps
	// the one made. Pushes to endpoints are signed with it.
	Key     func() string
	SaveKey func(ctx context.Context, key string) error
	// Contact is the URL a push service's operator may turn to about what is sent; empty for
	// none.
	Contact string
	// AllowPrivate lets UnifiedPush endpoints be inside the server's network; Proxy is the
	// outbound proxy the internet is reached through, empty for none.
	AllowPrivate func() bool
	Proxy        func() string
	// TTL is how long a push waits for a phone that is off: a day unless set.
	TTL time.Duration
}

// Sender seals alerts for phones and sends them: to FCM targets through the relay, to
// UnifiedPush endpoints straight, as Web Push requests.
type Sender struct {
	cfg   Config
	relay *pushrelay.Client
	// guarded posts to https endpoints: public addresses, unless private ones are
	// allowed; local to http ones: inside the network only, and only while allowed.
	guarded *http.Client
	local   *http.Client
	kit     *redkit.Kit
	log     logging.Logger

	keyMu sync.Mutex // held while a VAPID key is made, so one is

	mu      sync.Mutex
	unsaved pushrelay.Saved // a registration made that could not be kept, used until it is
}

func New(util *observability.Utility, cfg Config) (*Sender, error) {
	log := util.Logger.With("component", "push")

	kit, err := redkit.Register(redkit.Params{
		Manager: util.MetricsManager, Logger: log, Subsystem: "push", Buckets: redkit.MediumLongBuckets, Component: "push",
	})
	if err != nil {
		return nil, fmt.Errorf("push: register metrics: %w", err)
	}

	if cfg.TTL <= 0 {
		cfg.TTL = defaultTTL
	}

	private := cfg.AllowPrivate
	if private == nil {
		private = func() bool { return false }
	}

	// The relay is the admin's choice: inside the network too, such as one beside the
	// server in Compose; the internet through the outbound proxy.
	relayDial := webhook.GuardedDialer(func() bool { return true }, cfg.Proxy).DialContext

	return &Sender{
		cfg:     cfg,
		relay:   pushrelay.NewClient(client(relayDial, relayTimeout)),
		guarded: client(webhook.GuardedDialer(private, cfg.Proxy).DialContext, endpointTimeout),
		local:   client(webhook.InternalDialer(private).DialContext, endpointTimeout),
		kit:     kit,
		log:     log,
	}, nil
}

// client is a client through dial, answering within timeout and following no redirect;
// no proxy of the transport's, which would dial instead and hide the address: the guard's
// dialer goes through the outbound proxy itself.
func client(dial func(ctx context.Context, network, address string) (net.Conn, error), timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return errRedirected },
		Transport: &http.Transport{
			Proxy: nil, DialContext: dial, ForceAttemptHTTP2: true,
			TLSHandshakeTimeout: min(10*time.Second, timeout), ResponseHeaderTimeout: timeout,
			MaxIdleConns: 20, IdleConnTimeout: 90 * time.Second,
		},
	}
}

// Push seals plaintext for the target's phone and sends it.
func (s *Sender) Push(ctx context.Context, t domain.PushTarget, plaintext []byte) error {
	limit := MaxPlaintext
	if t.Kind == domain.PushFCM {
		limit = pushrelay.MaxPayload - Overhead
	}

	if len(plaintext) > limit {
		return ErrTooLong
	}

	body, err := Encrypt(plaintext, t.P256DH, t.Auth, padding(len(plaintext), limit))
	if err != nil {
		return err
	}

	switch t.Kind {
	case domain.PushFCM:
		return s.viaRelay(ctx, t, body)
	case domain.PushUnifiedPush:
		return s.toEndpoint(ctx, t, body)
	default:
		return fmt.Errorf("push: no kind of target %q", t.Kind)
	}
}

// padding is how many zero octets go after n octets: up to a multiple of padTo, within
// limit.
func padding(n, limit int) int {
	padded := (n + padTo - 1) / padTo * padTo
	return max(0, min(padded, limit)-n)
}

// viaRelay sends to an FCM target through the relay, registering with it first where
// this instance has not.
func (s *Sender) viaRelay(ctx context.Context, t domain.PushTarget, body []byte) (err error) {
	done := s.kit.Start(ctx, opRelay)
	defer func() { done(err == nil || errors.Is(err, domain.ErrPushGone)) }()

	relay := strings.TrimRight(strings.TrimSpace(s.cfg.RelayURL()), "/")
	if relay == "" {
		return errors.New("push: no push relay is set")
	}

	req := pushrelay.PushRequest{
		Token: t.Address, Payload: base64.RawURLEncoding.EncodeToString(body), TTL: int(s.cfg.TTL / time.Second),
	}

	for again := true; ; again = false {
		reg, err := s.registration(ctx, relay)
		if err != nil {
			return &domain.PushLater{Err: fmt.Errorf("push: registering with the relay: %w", err)}
		}

		_, err = s.relay.Push(ctx, relay, reg.Registration, req)

		var relayErr *pushrelay.Error

		switch {
		case err == nil:
			return nil
		case !errors.As(err, &relayErr):
			return &domain.PushLater{Err: err} // the relay unreachable
		case relayErr.Code == pushrelay.CodeTokenGone:
			return domain.ErrPushGone
		case relayErr.Code == pushrelay.CodeUnknownInstallation && again:
			// The relay lost this instance, or the registration was not its: register again,
			// once.
			s.forget(ctx, reg)
		case relayErr.Status == http.StatusTooManyRequests || relayErr.Status >= 500:
			return &domain.PushLater{After: relayErr.RetryAfter, Err: err}
		default:
			// Refused for good: a stale clock, a bad signature, or FCM's no.
			return err
		}
	}
}

// registration is this instance's registration with relay: the one kept, else one made
// now and kept.
func (s *Sender) registration(ctx context.Context, relay string) (pushrelay.Saved, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if saved, err := pushrelay.ParseSaved(s.cfg.Registration()); err == nil && sameRelay(saved.Relay, relay) {
		return saved, nil
	}

	if sameRelay(s.unsaved.Relay, relay) {
		return s.unsaved, nil
	}

	reg, err := s.relay.Register(ctx, relay)
	if err != nil {
		return pushrelay.Saved{}, err
	}

	saved := pushrelay.Saved{Relay: relay, Registration: reg}
	s.unsaved = pushrelay.Saved{}

	if err := s.cfg.Save(ctx, saved.String()); err != nil {
		// Kept here until it can be, so the relay is not asked again each time.
		s.unsaved = saved
		s.log.Warn(ctx, "Push relay registration not kept", logging.Err(err))
	} else {
		s.log.Info(ctx, "Registered with the push relay", "relay", hostOf(relay), "installation", reg.InstallationID)
	}

	return saved, nil
}

// forget drops a registration the relay does not know, unless another replaced it since.
func (s *Sender) forget(ctx context.Context, stale pushrelay.Saved) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.unsaved.InstallationID == stale.InstallationID {
		s.unsaved = pushrelay.Saved{}
	}

	if kept, err := pushrelay.ParseSaved(s.cfg.Registration()); err == nil && kept.InstallationID == stale.InstallationID {
		if err := s.cfg.Save(ctx, ""); err != nil {
			s.log.Warn(ctx, "Push relay registration not dropped", logging.Err(err))
		}
	}
}

func sameRelay(a, b string) bool {
	return a != "" && strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
}

// PublicKey is the key phones subscribe to their push service with, so that it takes pushes
// to them from this server alone.
func (s *Sender) PublicKey(ctx context.Context) (string, error) {
	k, err := s.key(ctx)
	if err != nil {
		return "", err
	}

	return k.Public(), nil
}

// key is this server's VAPID key: the one kept, else one made now and kept. One that could
// not be kept is not used, as every phone subscribed with it would stop at a restart.
func (s *Sender) key(ctx context.Context) (vapid.Key, error) {
	s.keyMu.Lock()
	defer s.keyMu.Unlock()

	if kept := s.cfg.Key(); kept != "" {
		k, err := vapid.ParseKey(kept)
		if err != nil {
			return vapid.Key{}, fmt.Errorf("push: the server's key for alerts %w", err)
		}

		return k, nil
	}

	k, err := vapid.NewKey()
	if err != nil {
		return vapid.Key{}, err
	}

	if err := s.cfg.SaveKey(ctx, k.String()); err != nil {
		return vapid.Key{}, fmt.Errorf("push: the server's key for alerts not kept: %w", err)
	}

	s.log.Info(ctx, "Made the server's key for alerts to phones")

	return k, nil
}

// toEndpoint posts to a UnifiedPush endpoint, an address the phone gave, as a Web Push
// request (RFC 8030) signed with the server's VAPID key (RFC 8292). Errors name the endpoint's host alone: its path is what lets anyone
// push to the phone.
func (s *Sender) toEndpoint(ctx context.Context, t domain.PushTarget, body []byte) (err error) {
	done := s.kit.Start(ctx, opEndpoint)
	defer func() { done(err == nil || errors.Is(err, domain.ErrPushGone)) }()

	if err := domain.PushEndpoint(t.Address); err != nil {
		return fmt.Errorf("push: the endpoint %w", err)
	}

	u, _ := url.Parse(t.Address)
	host := u.Hostname()

	c := s.guarded
	if u.Scheme == "http" {
		c = s.local // never across the internet in clear
	}

	key, err := s.key(ctx)
	if err != nil {
		return err
	}

	signed, err := key.Authorization(t.Address, s.cfg.Contact, time.Now())
	if err != nil {
		return fmt.Errorf("push: the endpoint at %s: %w", host, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("push: the endpoint at %s: %w", host, err)
	}

	req.Header.Set("Authorization", signed)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("TTL", strconv.Itoa(int(s.cfg.TTL/time.Second)))
	req.Header.Set("Urgency", "high")
	req.Header.Set("User-Agent", "Polythought-Push/1")

	res, err := c.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err // its message repeats the whole URL
		}

		err = fmt.Errorf("push: the endpoint at %s: %w", host, err)

		if errors.Is(err, webhook.ErrForbiddenAddress) || errors.Is(err, webhook.ErrPublicInClear) || errors.Is(err, errRedirected) {
			return err // where it may not go: trying again changes nothing
		}

		return &domain.PushLater{Err: err}
	}

	defer func() { _ = res.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxAnswer))

	switch {
	case res.StatusCode >= 200 && res.StatusCode < 300:
		return nil
	case res.StatusCode == http.StatusNotFound, res.StatusCode == http.StatusGone:
		return domain.ErrPushGone
	case res.StatusCode == http.StatusTooManyRequests, res.StatusCode >= 500:
		return &domain.PushLater{
			After: pushrelay.RetryAfter(res.Header.Get("Retry-After")),
			Err:   fmt.Errorf("push: the endpoint at %s answered %d", host, res.StatusCode),
		}
	default:
		return fmt.Errorf("push: the endpoint at %s answered %d", host, res.StatusCode)
	}
}

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}

	return ""
}
