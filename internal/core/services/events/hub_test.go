package events_test

import (
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/lein3000zzz/the-watchers/pkg/observability/metrics"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/events"
	metricsmocks "github.com/lein3000zzz/polythought-go/internal/mocks/metrics"
)

const (
	alice = domain.UserID("alice")
	bob   = domain.UserID("bob")
)

func newHub(t *testing.T) *events.Hub {
	t.Helper()

	hub, err := events.NewHub(observability.NoopUtility())
	require.NoError(t, err)

	return hub
}

func subscribe(t *testing.T, hub *events.Hub, user domain.UserID) *events.Subscription {
	t.Helper()

	s, err := hub.Subscribe(user, "")
	require.NoError(t, err)
	t.Cleanup(s.Close)

	return s
}

func execution(id domain.ExecutionID) domain.Execution {
	return domain.Execution{ID: id, WorkflowID: "wf-1", Status: domain.ExecutionSucceeded}
}

// received drains what is waiting on s without blocking.
func received(s *events.Subscription) []domain.ExecutionID {
	var ids []domain.ExecutionID

	for {
		select {
		case ev, ok := <-s.Events():
			if !ok {
				return ids
			}

			ids = append(ids, ev.Execution.ID)
		default:
			return ids
		}
	}
}

func TestHubDelivery(t *testing.T) {
	hub := newHub(t)
	aliceTab1 := subscribe(t, hub, alice)
	aliceTab2 := subscribe(t, hub, alice)
	bobTab := subscribe(t, hub, bob)

	hub.ExecutionFinished(alice, execution("ex-1"))
	hub.ExecutionFinished(bob, execution("ex-2"))
	hub.ExecutionFinished("nobody-listening", execution("ex-3"))

	tests := []struct {
		name string
		sub  *events.Subscription
		want []domain.ExecutionID
	}{
		{name: "every stream of the owner", sub: aliceTab1, want: []domain.ExecutionID{"ex-1"}},
		{name: "including a second tab", sub: aliceTab2, want: []domain.ExecutionID{"ex-1"}},
		{name: "never another user's", sub: bobTab, want: []domain.ExecutionID{"ex-2"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, received(tt.sub))
		})
	}
}

func TestHubCloseStopsDelivery(t *testing.T) {
	hub := newHub(t)
	s := subscribe(t, hub, alice)

	s.Close()
	s.Close() // twice is fine

	hub.ExecutionFinished(alice, execution("ex-1"))

	_, open := <-s.Events()
	assert.False(t, open)
}

func TestHubMakesRoomByClosingTheOldest(t *testing.T) {
	hub := newHub(t)

	subs := make([]*events.Subscription, events.MaxStreams)
	for i := range subs {
		subs[i] = subscribe(t, hub, alice)
	}

	bobs := subscribe(t, hub, bob)
	newest := subscribe(t, hub, alice) // one more than allowed

	_, open := <-subs[0].Events()
	assert.False(t, open, "the oldest stream made room")

	hub.ExecutionFinished(alice, execution("ex-1"))
	assert.Equal(t, []domain.ExecutionID{"ex-1"}, received(newest))
	assert.Equal(t, []domain.ExecutionID{"ex-1"}, received(subs[1]), "the others stay")

	hub.ExecutionFinished(bob, execution("ex-2"))
	assert.Equal(t, []domain.ExecutionID{"ex-2"}, received(bobs), "the limit is per user")
}

func TestHubDropsForSlowSubscribers(t *testing.T) {
	dropped := metricsmocks.NewMockCounter(t)
	dropped.EXPECT().Inc(metrics.Labels(nil)).Return(nil).Times(3)

	manager := metricsmocks.NewMockManager(t)
	manager.EXPECT().RegisterCounter(mock.Anything).Return(dropped, nil)

	hub, err := events.NewHub(observability.NewUtility(logging.Noop(), manager, observability.NoopUtility().TracerManager))
	require.NoError(t, err)

	stalled := subscribe(t, hub, alice)

	for i := range 64 + 3 { // the buffer holds 64
		hub.ExecutionFinished(alice, execution(domain.ExecutionID(rune('a'+i%26))))
	}

	assert.Len(t, received(stalled), 64, "the buffered events are still delivered")
}

// Held actions, orders, the kill switch and workflows switched reach their owner alone.
func TestHubKinds(t *testing.T) {
	hub := newHub(t)
	mine := subscribe(t, hub, alice)
	theirs := subscribe(t, hub, bob)

	since := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

	hub.ConfirmationChanged(alice, domain.ConfirmationAsked, domain.Confirmation{ID: "c-1", OwnerID: alice})
	hub.OrderChanged(domain.OrderEvent{Kind: domain.OrderEventFilled, Order: domain.PlacedOrder{
		ID: "o-1", OrderRequest: domain.OrderRequest{OwnerID: alice, WorkflowID: "wf-1"},
	}})
	hub.KillSwitchChanged(alice, true, since)
	hub.WorkflowSwitched(alice, "wf-1", domain.SwitchHold, since)

	var got []events.Event

	for range 4 {
		got = append(got, <-mine.Events())
	}

	assert.Equal(t, events.KindConfirmation, got[0].Kind)
	assert.Equal(t, domain.ConfirmationAsked, got[0].Confirmation.Change)
	assert.Equal(t, domain.ConfirmationID("c-1"), got[0].Confirmation.Confirmation.ID)
	assert.Equal(t, events.KindOrder, got[1].Kind)
	assert.Equal(t, domain.OrderID("o-1"), got[1].Order.Order.ID)
	assert.Equal(t, events.KillSwitchEvent{On: true, Since: since}, got[2].KillSwitch)
	assert.Equal(t, events.WorkflowEvent{WorkflowID: "wf-1", Switch: domain.SwitchHold, At: since}, got[3].Workflow)

	assert.Empty(t, received(theirs), "never another user's")
}

// A phone signed out loses its streams at once; the user's others stay.
func TestHubEndDevice(t *testing.T) {
	hub := newHub(t)

	browser := subscribe(t, hub, alice)

	phone, err := hub.Subscribe(alice, "d-1")
	require.NoError(t, err)

	other, err := hub.Subscribe(alice, "d-2")
	require.NoError(t, err)
	t.Cleanup(other.Close)

	hub.EndDevice("d-1")
	hub.EndDevice("") // nothing

	_, open := <-phone.Events()
	assert.False(t, open)

	hub.ExecutionFinished(alice, execution("ex-1"))
	assert.Equal(t, []domain.ExecutionID{"ex-1"}, received(browser))
	assert.Equal(t, []domain.ExecutionID{"ex-1"}, received(other))
}
