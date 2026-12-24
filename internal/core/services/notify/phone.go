package notify

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"time"
	"unicode/utf8"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
)

// The phone channel: alerts for the Polythought app, sealed for each of a user's phones
// and sent through FCM by the push relay, or to a UnifiedPush endpoint. Sends run on
// workers of their own, tried again with backoff, so a slow relay holds up no message on
// Telegram or by mail; a phone whose address is gone is dropped. Each phone is a send of
// its own, on the relay's workers or the endpoints', and no user has more than a few
// running at once: endpoints are the phones' choice, and some may never answer.

const (
	phoneQueueSize = 512
	// alertWorkers look up a user's phones; relayWorkers and endpointWorkers send.
	alertWorkers    = 2
	relayWorkers    = 4
	endpointWorkers = 8
	perUserSends    = 2
	parkedPerUser   = 32
	phoneAttempts   = 6
	// maxAlert is the most an alert's JSON may take, well inside what one push carries.
	maxAlert      = 2048
	maxAlertTitle = 120
	maxAlertBody  = 600
	firstRetry    = 5 * time.Second
	longestRetry  = 15 * time.Minute
)

// Alert is what a phone shows of a notification: which account on which server it is
// for, its kind, a title, a sentence and where it leads. It is sealed for the phone; the
// relay and the push services carry only ciphertext.
//
// A relay, or a push service, cannot read or forge an alert, but it can delay one or send
// it again. So the app drops an alert whose ID it has had, or that is older than a push
// may wait. One phone has a single FCM token for all its accounts, so the app opens an
// FCM alert with each account's key in turn: only the right one opens it.
type Alert struct {
	// ID is 16 random octets, base64url: one alert, the same on each phone.
	ID      string     `json:"id"`
	V       int        `json:"v"`
	Account string     `json:"account"`
	Server  string     `json:"server"`
	Kind    string     `json:"kind"`
	Title   string     `json:"title"`
	Body    string     `json:"body"`
	Link    string     `json:"link,omitempty"`
	Item    *AlertItem `json:"item,omitempty"`
	At      time.Time  `json:"at"`
}

// AlertItem is what an alert is about, for the app to act on: a confirmation to decide,
// by its ID.
type AlertItem struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// UserLookup finds a user, whose address labels the account their alerts are for.
type UserLookup interface {
	ByID(ctx context.Context, id domain.UserID) (domain.User, error)
}

// PhoneDeps is what the phone channel needs.
type PhoneDeps struct {
	Targets ports.PushTargetRepository
	Sender  ports.PushSender
	Users   UserLookup
	// On says whether an admin lets alerts go to phones; nil for always.
	On func() bool
	// Backoff is how long a failed send waits before its next try, the far end's
	// Retry-After at least; nil for 5 seconds, doubling, to 15 minutes.
	Backoff func(attempt int, after time.Duration) time.Duration
	// Tests limits the test alerts each phone is sent, by its device ID; nil for no limit.
	Tests ports.RateLimiter
}

// WithPhone sends notifications to the phones of users who choose it per kind.
func WithPhone(d PhoneDeps) Option {
	return func(s *Service) {
		if d.On == nil {
			d.On = func() bool { return true }
		}

		if d.Backoff == nil {
			d.Backoff = backoff
		}

		p := &phone{deps: d, alerts: make(chan phoneJob, phoneQueueSize), log: s.log}
		p.relay, p.endpoints = newLanes(relayWorkers, p.dropped), newLanes(endpointWorkers, p.dropped)
		s.phone = p
	}
}

// phonePref is the key a kind's phone choice is kept under.
func phonePref(k Kind) string {
	return k.Key + ".phone"
}

// SetPhonePref switches a kind on the user's phones on or off.
func (s *Service) SetPhonePref(ctx context.Context, p auth.Principal, key string, enabled bool) (Pref, error) {
	return s.set(ctx, p, key, phonePref, enabled)
}

// PushOn says whether notifications can go to phones now: an admin allows it.
func (s *Service) PushOn() bool {
	return s.phone != nil && s.phone.deps.On()
}

type phone struct {
	deps PhoneDeps
	// alerts are users' alerts, whose phones are looked up; relay sends to FCM phones,
	// endpoints to UnifiedPush ones.
	alerts    chan phoneJob
	relay     *lanes
	endpoints *lanes
	log       logging.Logger
}

// phoneJob is an alert for a user: for each of their phones, or for one, tried again.
type phoneJob struct {
	user  domain.UserID
	alert Alert
	plain []byte
	// targets are the user's phones when looked up already; nil to look them up.
	targets []domain.PushTarget
	target  *domain.PushTarget
	attempt int
}

// phoneUser queues an alert of k for user's phones. It never blocks: when the queue is
// full, the alert goes untold on phones.
func (s *Service) phoneUser(user domain.UserID, k Kind, title, body, link string) {
	s.phoneAlert(user, s.alert(k, title, body, link))
}

// phoneAlert queues a for user's phones, as phoneUser does.
func (s *Service) phoneAlert(user domain.UserID, a Alert) {
	if s.phone == nil {
		return
	}

	s.queuePhone(phoneJob{user: user, alert: a})
}

// phoneTold queues an alert of k for user's phones, and says whether it is on its way to
// one: false for a user without a phone, so a failure on another channel is not taken
// for telling them.
func (s *Service) phoneTold(ctx context.Context, user domain.UserID, k Kind, title, body, link string) bool {
	if s.phone == nil {
		return false
	}

	targets, err := s.phone.deps.Targets.PushTargets(ctx, user)
	if err != nil {
		s.log.Warn(ctx, "Phone alert skipped", "user_id", user, logging.Err(err))
		return false
	}

	if len(targets) == 0 {
		return false
	}

	return s.queuePhone(phoneJob{user: user, alert: s.alert(k, title, body, link), targets: targets})
}

func (s *Service) alert(k Kind, title, body, link string) Alert {
	id := make([]byte, 16)
	_, _ = cryptorand.Read(id) // never fails, as of Go 1.24

	return Alert{
		ID: base64.RawURLEncoding.EncodeToString(id), V: 1, Server: s.publicURL, Kind: k.Key,
		Title: title, Body: body, Link: link, At: s.now().UTC(),
	}
}

// queuePhone queues j without blocking, and says whether it did.
func (s *Service) queuePhone(j phoneJob) bool {
	select {
	case s.phone.alerts <- j:
		return true
	default:
		s.phone.dropped(j)
		return false
	}
}

func (p *phone) dropped(j phoneJob) {
	var device domain.DeviceID
	if j.target != nil {
		device = j.target.DeviceID
	}

	p.log.Warn(context.Background(), "Phone alert dropped: too many at once", "user_id", j.user, "device_id", device, "kind", j.alert.Kind)
}

// run sends the queued alerts until ctx is done.
func (p *phone) run(ctx context.Context) {
	for range alertWorkers {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case j := <-p.alerts:
					p.work(ctx, j)
				}
			}
		}()
	}

	p.relay.run(ctx, p.send)
	p.endpoints.run(ctx, p.send)
}

// lanesFor is where a send to t goes.
func (p *phone) lanesFor(t domain.PushTarget) *lanes {
	if t.Kind == domain.PushUnifiedPush {
		return p.endpoints
	}

	return p.relay
}

// work seals a user's alert and sends it to each of their phones.
func (p *phone) work(ctx context.Context, j phoneJob) {
	if !p.deps.On() {
		return
	}

	targets := j.targets
	if targets == nil {
		var err error
		if targets, err = p.deps.Targets.PushTargets(ctx, j.user); err != nil {
			p.log.Warn(ctx, "Phone alert skipped", "user_id", j.user, logging.Err(err))
			return
		}
	}

	if len(targets) == 0 {
		return
	}

	if p.deps.Users != nil {
		if u, err := p.deps.Users.ByID(ctx, j.user); err == nil {
			j.alert.Account = u.Email
		}
	}

	j.plain, j.targets = encodeAlert(j.alert), nil

	for _, t := range targets {
		one := j
		one.target = &t

		if !p.lanesFor(t).submit(one) {
			p.dropped(one)
		}
	}
}

// send sends j to its phone, and queues it to be tried again where that may work later.
func (p *phone) send(ctx context.Context, j phoneJob) {
	if !p.deps.On() {
		return
	}

	t := *j.target
	err := p.deps.Sender.Push(ctx, t, j.plain)

	var later *domain.PushLater

	switch {
	case err == nil:
	case errors.Is(err, domain.ErrPushGone):
		// The app is gone from the phone, or its address renewed: one renewed since stays.
		if err := p.deps.Targets.DeletePushTarget(ctx, t.DeviceID, t.Address); err != nil {
			p.log.Warn(ctx, "Gone phone not dropped", "device_id", t.DeviceID, logging.Err(err))
			return
		}

		p.log.Info(ctx, "Phone dropped: its push address is gone", "user_id", t.UserID, "device_id", t.DeviceID)
	case errors.As(err, &later) && j.attempt+1 < phoneAttempts:
		j.attempt++
		wait := p.deps.Backoff(j.attempt, later.After)

		p.log.Debug(ctx, "Phone alert to be tried again", "device_id", t.DeviceID, "in", wait, logging.Err(err))

		// Waiting, it holds no worker and no place of its user's.
		time.AfterFunc(wait, func() {
			if ctx.Err() == nil && !p.lanesFor(t).submit(j) {
				p.dropped(j)
			}
		})
	default:
		p.log.Warn(ctx, "Phone alert not sent", "device_id", t.DeviceID, "kind", j.alert.Kind, "attempts", j.attempt+1, logging.Err(err))
	}
}

// backoff is 5 seconds, doubling each try to 15 minutes, give or take a fifth, and never
// sooner than the far end asked.
func backoff(attempt int, after time.Duration) time.Duration {
	wait := min(firstRetry<<(attempt-1), longestRetry)
	wait += time.Duration((rand.Float64()*0.4 - 0.2) * float64(wait)) //nolint:gosec // jitter, not a secret

	return min(max(wait, after), 2*longestRetry)
}

// encodeAlert is the alert as the phone reads it: JSON of at most maxAlert octets, its
// title and body cut to fit.
func encodeAlert(a Alert) []byte {
	a.Title, a.Body = truncate(a.Title, maxAlertTitle), truncate(a.Body, maxAlertBody)

	for {
		var b bytes.Buffer

		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(a) // an Alert always encodes

		out := bytes.TrimSuffix(b.Bytes(), []byte("\n"))
		if len(out) <= maxAlert || a.Body == "" {
			return out
		}

		if half := utf8.RuneCountInString(a.Body) / 2; half >= 2 {
			a.Body = truncate(a.Body, half)
		} else {
			a.Body = ""
		}
	}
}
