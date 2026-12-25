package notify_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/notify"
)

// targets keeps phones in memory.
type targets struct {
	mu      sync.Mutex
	all     []domain.PushTarget
	deleted []string
}

func (r *targets) PushTargets(_ context.Context, user domain.UserID) ([]domain.PushTarget, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var out []domain.PushTarget

	for _, t := range r.all {
		if t.UserID == user {
			out = append(out, t)
		}
	}

	return out, nil
}

// SavePushTarget replaces the device's target, as the database does, and refuses another
// user's device.
func (r *targets) SavePushTarget(_ context.Context, t domain.PushTarget) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	for i, had := range r.all {
		if had.DeviceID != t.DeviceID {
			continue
		}

		if had.UserID != t.UserID {
			return domain.ErrNotFound
		}

		t.CreatedAt = had.CreatedAt
		r.all[i] = t

		return nil
	}

	r.all = append(r.all, t)

	return nil
}

func (r *targets) DeletePushTarget(_ context.Context, deviceID domain.DeviceID, address string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.deleted = append(r.deleted, string(deviceID))
	r.all = slices.DeleteFunc(r.all, func(t domain.PushTarget) bool { return t.DeviceID == deviceID && t.Address == address })

	return nil
}

func (r *targets) RemovePushTarget(_ context.Context, user domain.UserID, deviceID domain.DeviceID) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.all = slices.DeleteFunc(r.all, func(t domain.PushTarget) bool { return t.DeviceID == deviceID && t.UserID == user })

	return nil
}

func (r *targets) left() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	ids := make([]string, len(r.all))
	for i, t := range r.all {
		ids[i] = string(t.DeviceID)
	}

	return ids
}

// pusher stands in for the sender: what each device got, and errors to answer with, in
// turn, by device.
type pusher struct {
	mu     sync.Mutex
	got    map[string][]notify.Alert
	errs   map[string][]error
	tries  atomic.Int32
	keyErr error
	hold   chan struct{}            // while open, every push waits for it
	holds  map[string]chan struct{} // and pushes to a device, for its own
}

func newPusher() *pusher {
	return &pusher{got: map[string][]notify.Alert{}, errs: map[string][]error{}, holds: map[string]chan struct{}{}}
}

func (p *pusher) PublicKey(context.Context) (string, error) {
	return "the-server-key", p.keyErr
}

func (p *pusher) Push(ctx context.Context, t domain.PushTarget, plain []byte) error {
	p.tries.Add(1)

	device := string(t.DeviceID)

	p.mu.Lock()
	hold := p.hold
	if h, ok := p.holds[device]; ok {
		hold = h
	}
	p.mu.Unlock()

	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if errs := p.errs[device]; len(errs) > 0 {
		p.errs[device] = errs[1:]
		if errs[0] != nil {
			return errs[0]
		}
	}

	var a notify.Alert
	if err := json.Unmarshal(plain, &a); err != nil {
		return err
	}

	p.got[device] = append(p.got[device], a)

	return nil
}

// stall makes every push to device wait until the test ends, as an endpoint that takes
// the connection and never answers.
func (p *pusher) stall(t *testing.T, device string) {
	t.Helper()

	hold := make(chan struct{})

	p.mu.Lock()
	p.holds[device] = hold
	p.mu.Unlock()

	t.Cleanup(func() { close(hold) })
}

func (p *pusher) failWith(device string, errs ...error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.errs[device] = errs
}

func (p *pusher) alerts(device string) []notify.Alert {
	p.mu.Lock()
	defer p.mu.Unlock()

	return slices.Clone(p.got[device])
}

type users struct{}

func (users) ByID(_ context.Context, id domain.UserID) (domain.User, error) {
	if id == "alice" {
		return domain.User{ID: id, Email: "alice@example.com"}, nil
	}

	return domain.User{}, domain.ErrNotFound
}

type phoneDeps struct {
	deps

	targets *targets
	pusher  *pusher
	on      *atomic.Bool
	tests   *burst
}

// burst allows most of each key, and no more.
type burst struct {
	mu   sync.Mutex
	most int
	used map[string]int
}

func (b *burst) Allow(key string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.used[key] >= b.most {
		return false
	}

	b.used[key]++

	return true
}

var (
	alicePhone  = domain.PushTarget{DeviceID: "phone", UserID: "alice", Kind: domain.PushFCM, Address: "tok-1"}
	aliceTablet = domain.PushTarget{DeviceID: "tablet", UserID: "alice", Kind: domain.PushUnifiedPush, Address: "https://ntfy.example/up1"}
)

func newPhoneService(t *testing.T) (*notify.Service, phoneDeps) {
	t.Helper()

	_, d := newService(t, "https://poly.example")
	pd := phoneDeps{
		deps: d, targets: &targets{all: []domain.PushTarget{alicePhone, aliceTablet}}, pusher: newPusher(), on: &atomic.Bool{},
		tests: &burst{most: 2, used: map[string]int{}},
	}
	pd.on.Store(true)

	s := notify.New(d.messenger, d.prefs, d.workflows, "https://poly.example", logging.Noop(),
		notify.WithClock(d.clock.Now), notify.WithMail(d.mail), notify.WithPhone(notify.PhoneDeps{
			Targets: pd.targets, Sender: pd.pusher, Users: users{}, On: pd.on.Load,
			Backoff: func(int, time.Duration) time.Duration { return time.Millisecond },
			Tests:   pd.tests,
		}))

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	go s.Run(ctx)

	return s, pd
}

func TestPhonePrefs(t *testing.T) {
	ctx := context.Background()
	s, d := newPhoneService(t)

	admin := auth.Principal{User: domain.User{ID: "root", Role: domain.RoleAdmin}}

	got, err := s.Prefs(ctx, admin)
	require.NoError(t, err)

	on := map[string]bool{}
	for _, p := range got {
		on[p.Key] = p.Phone
	}

	assert.Equal(t, map[string]bool{
		"confirmation_asked": true, "approval_waiting": true, "workflow_failed": true, "workflow_paused": true,
		"live_trade_failed": true, "agent_spend_80": true, "agent_spend_cap": true, "session_key_expiring": true,
		"live_order_filled": true, "live_order_refused": true, "device_signed_in": true,
		"live_order_unfilled": false, "live_order_rests": false, "live_order_ended": false,
		"paper_order_filled": false, "paper_order_refused": false, "paper_order_unfilled": false,
		"paper_order_rests": false, "paper_order_ended": false,
		"plugin_crashed": false, "join_requested": false, "update_available": false,
	}, on, "what goes to phones by default")

	pref, err := s.SetPhonePref(ctx, alice, "workflow_failed", false)
	require.NoError(t, err)
	assert.False(t, pref.Phone)
	assert.True(t, pref.Enabled, "Telegram as it was")
	assert.Equal(t, map[string]bool{"workflow_failed.phone": false}, d.prefs.changed)

	_, err = s.SetPhonePref(ctx, alice, "update_available", true)
	require.ErrorIs(t, err, domain.ErrNotFound, "an admin's kind")

	assert.True(t, s.PushOn())
	d.on.Store(false)
	assert.False(t, s.PushOn(), "an admin turned push off")

	plain, _ := newService(t, "")
	assert.False(t, plain.PushOn(), "no phone channel at all")
}

// phoned waits until device got n alerts.
func phoned(t *testing.T, d phoneDeps, device string, n int) []notify.Alert {
	t.Helper()

	require.Eventually(t, func() bool { return len(d.pusher.alerts(device)) >= n }, 2*time.Second, time.Millisecond)

	got := d.pusher.alerts(device)
	assert.Len(t, got, n)

	return got
}

func TestPhoneAlerts(t *testing.T) {
	t.Run("a failure goes to every phone, sealed with what the app shows", func(t *testing.T) {
		s, d := newPhoneService(t)

		s.ExecutionFinished("alice", failed)

		ids := map[string]bool{}

		for _, device := range []string{"phone", "tablet"} {
			a := phoned(t, d, device, 1)[0]
			ids[a.ID] = true

			assert.Len(t, a.ID, 22, "16 random octets, base64url: the app drops one it has had")
			assert.Nil(t, a.Item)
			assert.Equal(t, 1, a.V)
			assert.Equal(t, "alice@example.com", a.Account)
			assert.Equal(t, "https://poly.example", a.Server)
			assert.Equal(t, "workflow_failed", a.Kind)
			assert.Equal(t, "Spreads <tight> failed", a.Title)
			assert.Equal(t, `Spreads <tight> failed. The error: node "hook": webhook to discord.com answered 404`, a.Body)
			assert.Equal(t, "https://poly.example/workflows/wf-1", a.Link)
			assert.Equal(t, now, a.At)
		}

		assert.Len(t, ids, 1, "one alert, the same on each phone")

		settle(t, d.deps, 1) // Telegram all the same

		_, err := s.ConfirmationAsked(context.Background(), asking)
		require.NoError(t, err)
		assert.NotContains(t, ids, phoned(t, d, "phone", 2)[1].ID, "each alert its own")
	})

	t.Run("not where the user switched it off, nor while an admin has push off", func(t *testing.T) {
		s, d := newPhoneService(t)

		_, err := s.SetPhonePref(context.Background(), alice, "workflow_failed", false)
		require.NoError(t, err)

		s.ExecutionFinished("alice", failed)
		settle(t, d.deps, 1)

		_, err = s.SetPhonePref(context.Background(), alice, "workflow_failed", true)
		require.NoError(t, err)
		d.on.Store(false)
		d.clock.set(now.Add(2 * time.Hour))

		s.ExecutionFinished("alice", failed)
		settle(t, d.deps, 2)

		assert.Zero(t, d.pusher.tries.Load())
	})

	t.Run("only to the phones, when Telegram and mail are off", func(t *testing.T) {
		s, d := newPhoneService(t)

		_, err := s.SetPref(context.Background(), alice, "live_trade_failed", false)
		require.NoError(t, err)

		order := domain.PlacedOrder{WorkflowID: "wf-1", Side: domain.SideBuy, Status: domain.OrderFailed}
		require.NoError(t, s.LiveTradeFailed(context.Background(), "alice", order))

		a := phoned(t, d, "phone", 1)[0]
		assert.Equal(t, "A live trade of Spreads <tight> failed", a.Title)
		assert.Zero(t, d.messenger.count())
	})

	t.Run("a held action, with where to confirm it", func(t *testing.T) {
		s, d := newPhoneService(t)

		_, err := s.ConfirmationAsked(context.Background(), asking)
		require.NoError(t, err)

		a := phoned(t, d, "phone", 1)[0]
		assert.Equal(t, "confirmation_asked", a.Kind)
		assert.Equal(t, "Claude <Code> asks you to confirm a live action", a.Title)
		assert.Equal(t, `Claude <Code> asks you to confirm: Run "Spread watch" by hand, which trades live. It waits until 13:00 on 14 October (UTC).`, a.Body)
		assert.Equal(t, "https://poly.example/settings/connected#confirmations", a.Link)
		assert.Equal(t, &notify.AlertItem{Type: "confirmation", ID: string(asking.ID)}, a.Item, "the one to confirm")
	})

	t.Run("a phone whose address is gone is dropped, the others kept", func(t *testing.T) {
		s, d := newPhoneService(t)
		d.pusher.failWith("tablet", domain.ErrPushGone)

		s.ExecutionFinished("alice", failed)
		phoned(t, d, "phone", 1)

		require.Eventually(t, func() bool { return slices.Equal(d.targets.left(), []string{"phone"}) }, time.Second, time.Millisecond)
	})

	t.Run("tried again with backoff while it fails for now, then given up", func(t *testing.T) {
		s, d := newPhoneService(t)
		later := &domain.PushLater{Err: errors.New("relay down")}
		d.pusher.failWith("phone", later, later, later)
		d.pusher.failWith("tablet", later, later, later, later, later, later, later)

		s.ExecutionFinished("alice", failed)

		phoned(t, d, "phone", 1)

		// Six tries in all for the tablet, then none more.
		require.Eventually(t, func() bool { return d.pusher.tries.Load() == 4+6 }, 2*time.Second, time.Millisecond)
		time.Sleep(30 * time.Millisecond)
		assert.Equal(t, int32(10), d.pusher.tries.Load())
		assert.Empty(t, d.pusher.alerts("tablet"))
		assert.Len(t, d.targets.left(), 2, "a phone failing for now is kept")
	})

	t.Run("refused for good, not tried again", func(t *testing.T) {
		s, d := newPhoneService(t)
		d.pusher.failWith("phone", errors.New("the endpoint answered 400"))

		s.ExecutionFinished("alice", failed)
		phoned(t, d, "tablet", 1)
		time.Sleep(30 * time.Millisecond)

		assert.Equal(t, int32(2), d.pusher.tries.Load())
		assert.Empty(t, d.pusher.alerts("phone"))
	})

	t.Run("a slow relay holds up no other channel", func(t *testing.T) {
		s, d := newPhoneService(t)

		hold := make(chan struct{})
		d.pusher.mu.Lock()
		d.pusher.hold = hold
		d.pusher.mu.Unlock()

		s.ExecutionFinished("alice", failed)
		settle(t, d.deps, 1) // on Telegram while the phones wait

		_, err := s.ConfirmationAsked(context.Background(), asking)
		require.NoError(t, err, "nor a held action's question")

		close(hold)
		phoned(t, d, "phone", 2)
	})

	t.Run("cut to fit one push", func(t *testing.T) {
		s, d := newPhoneService(t)

		long := asking
		long.What = strings.Repeat("🙂", 1000) // 600 of them, the most a body has, are still too many octets
		_, err := s.ConfirmationAsked(context.Background(), long)
		require.NoError(t, err)

		a := phoned(t, d, "phone", 1)[0]
		b, err := json.Marshal(a)
		require.NoError(t, err)
		assert.LessOrEqual(t, len(b), 2048)
		assert.True(t, strings.HasSuffix(a.Body, "🙂…"))
		assert.True(t, strings.HasPrefix(a.Body, "Claude <Code> asks you to confirm: 🙂"))
	})
}

// A reminder counts as told on phones only where the user has one: a user without one
// whose Telegram fails for now is reminded again.
func TestPhoneToldOnlyWithAPhone(t *testing.T) {
	ctx := context.Background()
	w := domain.Wallet{ID: "w-1", UserID: "alice", Label: "Main"}
	order := domain.PlacedOrder{WorkflowID: "wf-1", Side: domain.SideBuy, Status: domain.OrderFailed}

	t.Run("no phone: a Telegram failure comes back, to try again", func(t *testing.T) {
		s, d := newPhoneService(t)
		d.targets.mu.Lock()
		d.targets.all = nil
		d.targets.mu.Unlock()
		d.messenger.fail(errors.New("telegram: 502"))

		require.Error(t, s.RemindSessionKey(ctx, "alice", w, now.Add(time.Hour)))
		require.Error(t, s.LiveTradeFailed(ctx, "alice", order))
		assert.Zero(t, d.pusher.tries.Load())
	})

	t.Run("on its way to a phone, it is told", func(t *testing.T) {
		s, d := newPhoneService(t)
		d.messenger.fail(errors.New("telegram: 502"))

		require.NoError(t, s.RemindSessionKey(ctx, "alice", w, now.Add(time.Hour)))
		require.NoError(t, s.LiveTradeFailed(ctx, "alice", order))
		phoned(t, d, "phone", 2)
	})
}

// A user whose phones never answer holds up no other user's alerts.
func TestPhoneUsersKeptApart(t *testing.T) {
	ctx := context.Background()
	s, d := newPhoneService(t)

	d.targets.mu.Lock()
	for i := range 4 {
		device := "bob-" + strconv.Itoa(i)
		d.targets.all = append(d.targets.all, domain.PushTarget{
			DeviceID: domain.DeviceID(device), UserID: "bob", Kind: domain.PushUnifiedPush, Address: "https://slow.example/" + device,
		})
		d.pusher.stall(t, device)
	}
	d.targets.mu.Unlock()

	w := domain.Wallet{ID: "w-2", UserID: "bob", Label: "Bob's"}
	for range 4 {
		require.NoError(t, s.RemindSessionKey(ctx, "bob", w, now.Add(time.Hour)))
	}

	s.ExecutionFinished("alice", failed)

	phoned(t, d, "phone", 1)
	phoned(t, d, "tablet", 1)
}
