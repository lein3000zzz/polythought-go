package workflows_test

import (
	"context"
	"encoding/json"
	"fmt"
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

// holder holds every action it is asked to, as the confirmations service does where the
// user has them wait.
type holder struct {
	kinds    []domain.ConfirmKind
	whats    []string
	details  []string
	payloads []any
}

func (h *holder) Hold(_ context.Context, p auth.Principal, a domain.Ask) error {
	if p.Confirmed {
		return nil // as the confirmations service does, what the user confirmed matching
	}

	h.kinds, h.whats, h.details = append(h.kinds, a.Kind), append(h.whats, a.What), append(h.details, a.Detail)
	h.payloads = append(h.payloads, a.Payload)

	return &domain.AwaitingError{Confirmation: domain.Confirmation{ID: "c-1"}}
}

func (h *holder) Waits(p auth.Principal, _ domain.ConfirmKind) bool {
	return !p.Confirmed
}

func withConfirmations(t *testing.T, live bool) (*workflows.Service, deps, *holder) {
	t.Helper()

	d := deps{
		repo:       portsmocks.NewMockWorkflowRepository(t),
		executions: portsmocks.NewMockExecutionRepository(t),
		validator:  workflowsmocks.NewMockValidator(t),
		executor:   workflowsmocks.NewMockExecutor(t),
		supervisor: workflowsmocks.NewMockSupervisor(t),
	}
	d.validator.EXPECT().Validate(mock.Anything, mock.Anything).Return(nil).Maybe()

	scope := domain.ScopePaper
	if live {
		scope = domain.ScopeLive
	}

	h := &holder{}
	svc := workflows.New(d.repo, d.executions, d.validator, d.executor, d.supervisor, logging.Noop(),
		workflows.WithClock(func() time.Time { return now }), workflows.WithLimits(workflows.DefaultLimits()),
		workflows.WithTradeScope(func(context.Context, domain.Workflow) (domain.Scope, error) { return scope, nil }),
		workflows.WithConfirmations(h))

	return svc, d, h
}

func manualFlow() domain.Workflow {
	w := stored
	w.Nodes = []domain.NodeSpec{{ID: "manual", Type: "trigger.manual"}}

	return w
}

// A token's or an agent's switching on, running or changing a workflow that trades live
// waits for its user where they say so (D406); on paper it goes ahead.
func TestLiveActionsWait(t *testing.T) {
	ctx := context.Background()

	t.Run("switching on and running", func(t *testing.T) {
		svc, d, h := withConfirmations(t, true)
		d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(manualFlow(), nil)
		d.repo.EXPECT().Count(mock.Anything, domain.UserID("u-1")).Return(1, 0, nil)

		_, err := svc.Activate(ctx, agentOn, "wf-1")
		require.ErrorIs(t, err, domain.ErrAwaitsConfirmation)

		_, err = svc.Run(ctx, agentOn, "wf-1", "", workflows.Call{})
		require.ErrorIs(t, err, domain.ErrAwaitsConfirmation, "nothing executed meanwhile")

		assert.Equal(t, []domain.ConfirmKind{domain.ConfirmSwitchOn, domain.ConfirmRun}, h.kinds)
		assert.Equal(t, `Run "Spread watch" by hand, which trades live`, h.whats[1])
	})

	t.Run("a run with a body and a query waits with them, to run with them once confirmed", func(t *testing.T) {
		svc, d, h := withConfirmations(t, true)

		w := stored
		w.Nodes = []domain.NodeSpec{{ID: "hook", Type: "trigger.webhook"}}
		d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(w, nil)

		call := workflows.Call{Body: json.RawMessage(`{"side":"yes"}`), Query: map[string][]string{"city": {"nyc"}}}

		_, err := svc.Run(ctx, agentOn, "wf-1", "", call)
		require.ErrorIs(t, err, domain.ErrAwaitsConfirmation, "nothing executed meanwhile")

		assert.Equal(t, []domain.ConfirmKind{domain.ConfirmRun}, h.kinds)
		assert.Equal(t, workflows.RunAsked{Trigger: "hook", Version: 3, Call: call}, h.payloads[0])
		assert.Equal(t, `Called with body {"side":"yes"} and query {"city":["nyc"]}`, h.details[0], "for the user to read first")
	})

	t.Run("a null body and an empty query are nothing, held as such", func(t *testing.T) {
		svc, d, h := withConfirmations(t, true)
		d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(manualFlow(), nil)

		_, err := svc.Run(ctx, agentOn, "wf-1", "", workflows.Call{Body: json.RawMessage(" null "), Query: map[string][]string{}})
		require.ErrorIs(t, err, domain.ErrAwaitsConfirmation)

		assert.Equal(t, workflows.RunAsked{Trigger: "manual", Version: 3}, h.payloads[0], "as a confirmed run carries it out")
		assert.Empty(t, h.details[0])
	})

	t.Run("a run with nothing asks as before", func(t *testing.T) {
		data, err := json.Marshal(workflows.RunAsked{Trigger: "manual", Version: 3})
		require.NoError(t, err)
		assert.JSONEq(t, `{"trigger":"manual","version":3}`, string(data), "runs held before carry out the same")
	})

	t.Run("changing one that is on", func(t *testing.T) {
		svc, d, h := withConfirmations(t, true)

		on := manualFlow()
		on.Active = true
		d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(on, nil)

		_, err := svc.Update(ctx, agentOn, "wf-1", 3, definitionOf(manualFlow()))
		require.ErrorIs(t, err, domain.ErrAwaitsConfirmation, "nothing saved meanwhile")
		assert.Equal(t, []domain.ConfirmKind{domain.ConfirmChange}, h.kinds)
	})

	t.Run("a change says what it changes, by the name it has (A3)", func(t *testing.T) {
		svc, d, h := withConfirmations(t, true)

		on := manualFlow()
		on.Active = true
		d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(on, nil)

		renamed := definitionOf(manualFlow())
		renamed.Name = "Harmless"
		renamed.Nodes = append(renamed.Nodes, domain.NodeSpec{ID: "note", Type: "util.noop", Params: map[string]any{"text": "hi"}})

		_, err := svc.Update(ctx, agentOn, "wf-1", 3, renamed)
		require.ErrorIs(t, err, domain.ErrAwaitsConfirmation)
		assert.Equal(t, `Change "Spread watch", which trades live and is on`, h.whats[0])
		assert.Equal(t, "Name: \"Spread watch\" → \"Harmless\"\n+ node note (util.noop): text \"hi\"", h.details[0])
	})

	t.Run("confirmed, only at the version asked for (A4)", func(t *testing.T) {
		svc, d, h := withConfirmations(t, true)
		d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(manualFlow(), nil)
		d.repo.EXPECT().Count(mock.Anything, domain.UserID("u-1")).Return(1, 0, nil).Maybe()

		asked := func(kind domain.ConfirmKind, version int) auth.Principal {
			p := agentOn
			p.Confirmed = true
			p.Confirming = &domain.Confirmation{
				Kind: kind, WorkflowID: "wf-1", Payload: []byte(fmt.Sprintf(`{"version":%d}`, version)),
			}

			return p
		}

		_, err := svc.Activate(ctx, asked(domain.ConfirmSwitchOn, 2), "wf-1")
		require.ErrorIs(t, err, domain.ErrConflict, "saved again since: version 3 now")
		assert.Contains(t, err.Error(), "version 2 then and 3 now")

		_, err = svc.Run(ctx, asked(domain.ConfirmRun, 2), "wf-1", "", workflows.Call{})
		require.ErrorIs(t, err, domain.ErrConflict)
		assert.Empty(t, h.kinds, "refused, not asked again")

		d.repo.EXPECT().SetActive(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1"), true, now, mock.Anything).Return(nil)
		d.supervisor.EXPECT().Start(mock.Anything)

		_, err = svc.Activate(ctx, asked(domain.ConfirmSwitchOn, 3), "wf-1")
		require.NoError(t, err, "the version confirmed")
	})

	t.Run("on paper, and confirmed", func(t *testing.T) {
		svc, d, h := withConfirmations(t, false)
		d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(manualFlow(), nil)
		d.repo.EXPECT().Count(mock.Anything, domain.UserID("u-1")).Return(1, 0, nil)
		d.repo.EXPECT().SetActive(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1"), true, now, mock.Anything).Return(nil)
		d.supervisor.EXPECT().Start(mock.Anything)

		_, err := svc.Activate(ctx, agentOn, "wf-1")
		require.NoError(t, err)
		assert.Empty(t, h.kinds, "nothing to hold on paper")

		live, d, h := withConfirmations(t, true)
		d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(manualFlow(), nil)
		d.repo.EXPECT().Count(mock.Anything, domain.UserID("u-1")).Return(1, 0, nil)
		d.repo.EXPECT().SetActive(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1"), true, now, mock.Anything).Return(nil)
		d.supervisor.EXPECT().Start(mock.Anything)

		confirmed := agentOn
		confirmed.Confirmed = true

		_, err = live.Activate(ctx, confirmed, "wf-1")
		require.NoError(t, err)
		assert.Empty(t, h.kinds, "the user confirmed it")
	})
}
