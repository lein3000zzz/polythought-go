package confirmations_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/confirmations"
)

var (
	phone  = auth.Principal{User: alice, DeviceID: "d-1", DeviceName: "Pixel 9"}
	signed = auth.Principal{User: alice, DeviceID: "d-1", DeviceName: "Pixel 9", SteppedUp: true}
)

// On their phone, the user refuses as at a browser, and confirms with a signed request.
func TestDecideOnPhone(t *testing.T) {
	ctx := context.Background()
	clock := at
	svc, _ := newService(t, &clock)

	ask := domain.Ask{Kind: domain.ConfirmRun, WorkflowID: "wf-1", What: "Run it", Payload: map[string]string{"trigger": "manual"}}

	t.Run("refusing lowers risk: no signature", func(t *testing.T) {
		c := held(t, svc.Hold(ctx, agent, ask))

		refused, err := svc.Refuse(ctx, phone, c.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.ConfirmRefused, refused.Status)
		assert.Equal(t, domain.ConfirmViaPhone, refused.DecidedVia)
	})

	t.Run("confirming takes the signature", func(t *testing.T) {
		c := held(t, svc.Hold(ctx, agent, ask))

		_, err := svc.Confirm(ctx, phone, c.ID)
		require.ErrorIs(t, err, domain.ErrStepUpRequired)

		still, err := svc.Get(ctx, atDesk, c.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.ConfirmPending, still.Status, "it still waits")

		confirmed, err := svc.Confirm(ctx, signed, c.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.ConfirmViaPhone, confirmed.DecidedVia)
		require.NoError(t, svc.Wait(ctx))
	})

	t.Run("a phone's own action is never held", func(t *testing.T) {
		err := svc.Hold(ctx, phone, domain.Ask{Kind: domain.ConfirmKillOff, What: "Turn your kill switch off"})
		require.ErrorIs(t, err, domain.ErrStepUpRequired)
		require.NotErrorIs(t, err, domain.ErrAwaitsConfirmation)

		require.NoError(t, svc.Hold(ctx, signed, domain.Ask{Kind: domain.ConfirmKillOff, What: "Turn your kill switch off"}),
			"signed, it is the user's own")
		assert.False(t, svc.Waits(signed, domain.ConfirmRun))
	})

	t.Run("never in an agent's window", func(t *testing.T) {
		asks := phone
		asks.User.AskInAgent = true

		c := held(t, svc.Hold(ctx, agent, ask))
		_, err := svc.ConfirmInWindow(ctx, asks, c.ID)
		require.ErrorIs(t, err, domain.ErrForbidden)
	})
}

// events keeps what the live event stream was told.
type events struct {
	mu   sync.Mutex
	seen []string
}

func (e *events) ConfirmationChanged(_ domain.UserID, change domain.ConfirmationChange, c domain.Confirmation) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.seen = append(e.seen, string(change)+" "+string(c.Status))
}

func (e *events) list() []string {
	e.mu.Lock()
	defer e.mu.Unlock()

	return append([]string(nil), e.seen...)
}

// The user's open apps hear of each held action asked, decided, carried out or expired.
func TestConfirmationEvents(t *testing.T) {
	ctx := context.Background()
	clock := at
	stream := &events{}

	var (
		mu      sync.Mutex
		waiting []func()
		waits   []time.Duration
	)

	repo := &memRepo{rows: map[domain.ConfirmationID]domain.Confirmation{}}
	svc := confirmations.New(repo, &users{}, logging.Noop(),
		confirmations.WithClock(func() time.Time { return clock }),
		confirmations.WithExpiry(func() time.Duration { return time.Hour }),
		confirmations.WithEvents(stream),
		confirmations.WithAfter(func(d time.Duration, f func()) {
			mu.Lock()
			defer mu.Unlock()

			waits, waiting = append(waits, d), append(waiting, f)
		}))
	svc.Handle(domain.ConfirmRun, func(context.Context, auth.Principal, domain.Confirmation) (string, error) { return "ran", nil })

	ask := domain.Ask{Kind: domain.ConfirmRun, WorkflowID: "wf-1", What: "Run it"}

	confirmed := held(t, svc.Hold(ctx, agent, ask))
	_, err := svc.Confirm(ctx, atDesk, confirmed.ID)
	require.NoError(t, err)
	require.NoError(t, svc.Wait(ctx))

	refused := held(t, svc.Hold(ctx, agent, ask))
	_, err = svc.Refuse(ctx, atDesk, refused.ID)
	require.NoError(t, err)

	held(t, svc.Hold(ctx, agent, ask))

	assert.Equal(t, []string{
		"asked pending", "decided confirmed", "finished done",
		"asked pending", "decided refused",
		"asked pending",
	}, stream.list())

	// An hour on, each looks at its own: the unanswered one alone expired.
	clock = clock.Add(time.Hour + time.Second)

	mu.Lock()
	assert.Equal(t, []time.Duration{time.Hour + time.Second, time.Hour + time.Second, time.Hour + time.Second}, waits)
	for _, f := range waiting {
		f()
	}
	mu.Unlock()

	assert.Equal(t, "expired expired", stream.list()[len(stream.list())-1])
	assert.Len(t, stream.list(), 7)
}
