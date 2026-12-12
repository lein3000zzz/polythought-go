package workflows_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/workflows"
	portsmocks "github.com/lein3000zzz/polythought-go/internal/mocks/ports"
	workflowsmocks "github.com/lein3000zzz/polythought-go/internal/mocks/workflows"
)

// switchStream is the live event stream: the switches it was told, by owner.
type switchStream struct {
	mu   sync.Mutex
	seen []string
}

func (s *switchStream) WorkflowSwitched(owner domain.UserID, workflow domain.WorkflowID, kind domain.SwitchKind, _ time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.seen = append(s.seen, string(owner)+" "+string(workflow)+" "+string(kind))
}

func withStream(t *testing.T) (*workflows.Service, deps, *switchStream) {
	t.Helper()

	d := deps{
		repo:       portsmocks.NewMockWorkflowRepository(t),
		executions: portsmocks.NewMockExecutionRepository(t),
		validator:  workflowsmocks.NewMockValidator(t),
		executor:   workflowsmocks.NewMockExecutor(t),
		supervisor: workflowsmocks.NewMockSupervisor(t),
	}
	d.validator.EXPECT().Validate(mock.Anything, mock.Anything).Return(nil).Maybe()

	stream := &switchStream{}
	svc := workflows.New(d.repo, d.executions, d.validator, d.executor, d.supervisor, logging.Noop(),
		workflows.WithClock(func() time.Time { return now }), workflows.WithLimits(workflows.DefaultLimits()),
		workflows.WithSwitchEvents(stream))

	return svc, d, stream
}

// From a phone, switching a workflow off goes ahead; switching one on, or running one now,
// takes a signed request, whatever it trades; and the owner's open apps hear of each switch.
func TestPhoneSwitches(t *testing.T) {
	ctx := context.Background()
	phone := auth.Principal{User: alice.User, DeviceID: "d-1"}
	signed := phone
	signed.SteppedUp = true

	t.Run("on and run, unsigned: refused before anything is read", func(t *testing.T) {
		svc, _, stream := withStream(t)

		_, err := svc.Activate(ctx, phone, "wf-1")
		require.ErrorIs(t, err, domain.ErrStepUpRequired)

		_, err = svc.Run(ctx, phone, "wf-1", "", workflows.Call{})
		require.ErrorIs(t, err, domain.ErrStepUpRequired)

		assert.Empty(t, stream.seen)
	})

	t.Run("on, signed, as the user", func(t *testing.T) {
		svc, d, stream := withStream(t)
		d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(stored, nil)
		d.repo.EXPECT().Count(mock.Anything, domain.UserID("u-1")).Return(1, 0, nil)
		d.repo.EXPECT().SetActive(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1"), true, now, domain.Actor{}).Return(nil)
		d.supervisor.EXPECT().Start(mock.Anything)

		w, err := svc.Activate(ctx, signed, "wf-1")
		require.NoError(t, err)
		assert.True(t, w.ActedBy.IsUser(), "the user switched it on, on their phone")
		assert.Equal(t, []string{"u-1 wf-1 on"}, stream.seen)
	})

	t.Run("off, unsigned", func(t *testing.T) {
		svc, d, stream := withStream(t)
		d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(active(stored), nil)
		d.repo.EXPECT().SetActive(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1"), false, now, domain.Actor{}).Return(nil)
		d.supervisor.EXPECT().Stop(domain.WorkflowID("wf-1"))

		_, err := svc.SwitchOff(ctx, phone, "wf-1", false)
		require.NoError(t, err)
		assert.Equal(t, []string{"u-1 wf-1 off"}, stream.seen)
	})

	t.Run("held off and released by an admin: the owner hears", func(t *testing.T) {
		svc, d, stream := withStream(t)
		admin := auth.Principal{User: domain.User{ID: "root", Role: domain.RoleAdmin}, SessionID: "s-0"}

		d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(active(stored), nil).Once()
		d.repo.EXPECT().SetActive(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1"), false, now, domain.Actor{}).Return(nil)
		d.repo.EXPECT().SetHold(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1"), mock.Anything).Return(nil)
		d.supervisor.EXPECT().Stop(domain.WorkflowID("wf-1"))

		_, err := svc.AdminSwitchOff(ctx, admin, "u-1", "wf-1", "too many runs", true)
		require.NoError(t, err)
		assert.Equal(t, []string{"u-1 wf-1 hold"}, stream.seen)
	})
}
