// Package events tells signed-in users, as it happens, what their workflows do: the live
// event stream their open apps listen to.
package events

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/lein3000zzz/the-watchers/pkg/observability/metrics"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

var _ ports.ExecutionNotifier = (*Hub)(nil)

const (
	defaultBuffer = 64

	// MaxStreams bounds the live connections one user holds. Opening one more closes the
	// oldest: a tab closed a moment ago may not have been noticed yet, and a fresh one
	// should always work.
	MaxStreams = 8
)

// Kind is what an event is about.
type Kind string

const (
	KindExecution    Kind = "execution"    // an execution finished
	KindConfirmation Kind = "confirmation" // a held action was asked, decided, carried out or expired
	KindOrder        Kind = "order"        // an order was placed, or changed after
	KindKillSwitch   Kind = "kill_switch"  // the kill switch went on or off
	KindWorkflow     Kind = "workflow"     // a workflow was switched on or off, held off or released
)

// Event is something that happened to one of a user's workflows or their account. Kind
// says which of its parts is set.
type Event struct {
	Kind Kind

	Execution    domain.Execution
	Confirmation ConfirmationEvent
	Order        domain.OrderEvent
	KillSwitch   KillSwitchEvent
	Workflow     WorkflowEvent
}

// ConfirmationEvent is a held action as it is now, and what happened to it.
type ConfirmationEvent struct {
	Change       domain.ConfirmationChange
	Confirmation domain.Confirmation
}

// KillSwitchEvent is the user's kill switch as it is now: on since Since, or off.
type KillSwitchEvent struct {
	On    bool
	Since time.Time
}

// WorkflowEvent is one of the user's workflows switched: on, off, hold or release.
type WorkflowEvent struct {
	WorkflowID domain.WorkflowID
	Switch     domain.SwitchKind
	At         time.Time
}

// Hub hands each user the events of their own workflows. Delivery never blocks: a
// subscriber whose buffer is full misses the event, which is counted, so a stalled
// browser cannot hold up executions.
type Hub struct {
	log     logging.Logger
	dropped metrics.Counter
	buffer  int

	mu   sync.Mutex
	subs map[domain.UserID]map[*Subscription]struct{}
	seq  uint64 // orders subscriptions, oldest first
}

func NewHub(util *observability.Utility) (*Hub, error) {
	dropped, err := util.MetricsManager.RegisterCounter(metrics.CounterDefinition{
		Definition: metrics.Definition{
			Namespace: metrics.DefaultNamespace,
			Subsystem: "events",
			Name:      "dropped_total",
			Help:      "Events a slow subscriber missed.",
		},
	})
	if err != nil {
		return nil, fmt.Errorf("events: register metrics: %w", err)
	}

	return &Hub{
		log:     util.Logger.With("component", "events"),
		dropped: dropped,
		buffer:  defaultBuffer,
		subs:    make(map[domain.UserID]map[*Subscription]struct{}),
	}, nil
}

// Subscription receives one user's events until it is closed.
type Subscription struct {
	hub    *Hub
	user   domain.UserID
	device domain.DeviceID // the phone it is for; empty for a browser or a token
	seq    uint64
	events chan Event
	once   sync.Once
}

func (s *Subscription) Events() <-chan Event {
	return s.events
}

// Close stops delivery and closes Events. It is safe to call more than once.
func (s *Subscription) Close() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()

	s.closeLocked()
}

// closeLocked is Close for callers holding the hub's lock.
func (s *Subscription) closeLocked() {
	s.once.Do(func() {
		delete(s.hub.subs[s.user], s)
		if len(s.hub.subs[s.user]) == 0 {
			delete(s.hub.subs, s.user)
		}

		close(s.events)
	})
}

// Subscribe starts delivering user's events, to one of their phones when device is set.
// Past MaxStreams, the user's oldest subscription is closed to make room.
func (h *Hub) Subscribe(user domain.UserID, device domain.DeviceID) (*Subscription, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if len(h.subs[user]) >= MaxStreams {
		var oldest *Subscription
		for s := range h.subs[user] {
			if oldest == nil || s.seq < oldest.seq {
				oldest = s
			}
		}

		oldest.closeLocked()
	}

	h.seq++
	s := &Subscription{hub: h, user: user, device: device, seq: h.seq, events: make(chan Event, h.buffer)}

	if h.subs[user] == nil {
		h.subs[user] = make(map[*Subscription]struct{})
	}

	h.subs[user][s] = struct{}{}

	return s, nil
}

// EndDevice closes the streams of a phone signed out: its tokens ended, and so does what
// it opened with them.
func (h *Hub) EndDevice(device domain.DeviceID) {
	if device == "" {
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	for _, subs := range h.subs {
		for s := range subs {
			if s.device == device {
				s.closeLocked()
			}
		}
	}
}

// ExecutionFinished delivers e to the owner's subscribers.
func (h *Hub) ExecutionFinished(owner domain.UserID, e domain.Execution) {
	h.publish(owner, Event{Kind: KindExecution, Execution: e})
}

// ConfirmationChanged delivers what happened to one of the owner's held actions.
func (h *Hub) ConfirmationChanged(owner domain.UserID, change domain.ConfirmationChange, c domain.Confirmation) {
	h.publish(owner, Event{Kind: KindConfirmation, Confirmation: ConfirmationEvent{Change: change, Confirmation: c}})
}

// OrderChanged delivers what happened to an order to its owner's subscribers.
func (h *Hub) OrderChanged(e domain.OrderEvent) {
	h.publish(e.Order.OwnerID, Event{Kind: KindOrder, Order: e})
}

// KillSwitchChanged delivers the owner's kill switch going on or off.
func (h *Hub) KillSwitchChanged(owner domain.UserID, on bool, since time.Time) {
	h.publish(owner, Event{Kind: KindKillSwitch, KillSwitch: KillSwitchEvent{On: on, Since: since}})
}

// WorkflowSwitched delivers one of the owner's workflows switched on or off, held off or
// released.
func (h *Hub) WorkflowSwitched(owner domain.UserID, workflow domain.WorkflowID, kind domain.SwitchKind, at time.Time) {
	h.publish(owner, Event{Kind: KindWorkflow, Workflow: WorkflowEvent{WorkflowID: workflow, Switch: kind, At: at}})
}

func (h *Hub) publish(user domain.UserID, ev Event) {
	if user == "" {
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	for s := range h.subs[user] {
		select {
		case s.events <- ev:
		default:
			if err := h.dropped.Inc(nil); err != nil {
				h.log.Warn(context.Background(), "Failed to increment metric", logging.Err(err))
			}
		}
	}
}
