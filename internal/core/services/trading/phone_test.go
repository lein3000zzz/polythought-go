package trading_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
)

// liveEvents keeps what the live event stream was told.
type liveEvents struct {
	mu     sync.Mutex
	orders []domain.OrderEventKind
	kills  []string
}

func (s *liveEvents) OrderChanged(e domain.OrderEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.orders = append(s.orders, e.Kind)
}

func (s *liveEvents) KillSwitchChanged(owner domain.UserID, on bool, since time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	what := string(owner) + " off"
	if on {
		what = string(owner) + " on since " + since.Format(time.RFC3339)
	}

	s.kills = append(s.kills, what)
}

func (s *liveEvents) seen() ([]domain.OrderEventKind, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]domain.OrderEventKind(nil), s.orders...), append([]string(nil), s.kills...)
}

// From a phone, the kill switch goes on at once, and off only signed; the user's open
// apps hear of each change, and of each order.
func TestKillSwitchFromPhone(t *testing.T) {
	ctx := context.Background()
	events := &liveEvents{}
	us := &users{m: map[domain.UserID]domain.User{}}

	l := liveService(t, func(d *trading.Deps) {
		d.Users = us
		d.Caps = func() domain.LiveCaps { return domain.LiveCaps{} }
		d.Events = events
	})

	phone := auth.Principal{User: domain.User{ID: "alice"}, DeviceID: "d-1"}

	ks, err := l.svc.SetKillSwitch(ctx, phone, true)
	require.NoError(t, err)
	assert.True(t, ks.On)

	_, err = l.svc.SetKillSwitch(ctx, phone, true)
	require.NoError(t, err, "on again: no change")

	_, err = l.svc.SetKillSwitch(ctx, phone, false)
	require.ErrorIs(t, err, domain.ErrStepUpRequired)

	u, _ := us.ByID(ctx, "alice")
	assert.True(t, u.LiveStopped(), "still on")

	signed := phone
	signed.SteppedUp = true

	_, err = l.svc.SetKillSwitch(ctx, signed, false)
	require.NoError(t, err, "signed, as at a browser: no hold")

	u, _ = us.ByID(ctx, "alice")
	assert.False(t, u.LiveStopped())

	_, kills := events.seen()
	assert.Equal(t, []string{"alice on since " + at.Format(time.RFC3339), "alice off"}, kills)

	// A resting order, then cancelled from the phone: that lowers risk.
	l.exchange.placed = ports.LivePlacement{ID: "0xabc", State: ports.LiveResting}

	o, err := l.svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"))
	require.NoError(t, err)
	require.Equal(t, domain.OrderOpen, o.Status)

	l.exchange.cancel = ports.LiveCancel{Canceled: true}
	l.exchange.states = []ports.LiveOrderState{{State: ports.LiveDone}}

	cancelled, err := l.svc.Cancel(ctx, phone, "wf", o.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.OrderCanceled, cancelled.Status)

	orders, _ := events.seen()
	assert.Equal(t, []domain.OrderEventKind{domain.OrderEventRested, domain.OrderEventCanceled}, orders)
}
