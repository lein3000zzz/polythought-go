package workflows_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/workflows"
)

// beforeChange is a workflow with a node to keep as it is, one to change and one to
// remove, the last two connected.
func beforeChange() domain.Workflow {
	w := stored
	w.Nodes = []domain.NodeSpec{
		{ID: "manual", Type: "trigger.manual"},
		{ID: "log", Type: "output.log", Params: map[string]any{"message": "a"}},
		{ID: "old", Type: "output.log"},
	}
	w.Connections = []domain.Connection{
		{From: "manual", FromPort: "main", To: "log", ToPort: "main"},
		{From: "log", FromPort: "main", To: "old", ToPort: "main"},
	}

	return w
}

// aChange keeps manual, moved on the canvas only, changes log's message, removes old and
// adds new in its place.
func aChange() workflows.Definition {
	return workflows.Definition{
		Name: "Spread watch",
		Nodes: []domain.NodeSpec{
			{ID: "manual", Type: "trigger.manual", Position: domain.CanvasPosition{X: 40, Y: 80}},
			{ID: "log", Type: "output.log", Params: map[string]any{"message": "b"}},
			{ID: "new", Type: "output.log"},
		},
		Connections: []domain.Connection{
			{From: "manual", FromPort: "main", To: "log", ToPort: "main"},
			{From: "log", FromPort: "main", To: "new", ToPort: "main"},
		},
	}
}

var aChangeChanges = workflows.Changes{
	NodesAdded:         []domain.NodeID{"new"},
	NodesRemoved:       []domain.NodeID{"old"},
	NodesChanged:       []domain.NodeID{"log"},
	ConnectionsAdded:   []domain.Connection{{From: "log", FromPort: "main", To: "new", ToPort: "main"}},
	ConnectionsRemoved: []domain.Connection{{From: "log", FromPort: "main", To: "old", ToPort: "main"}},
}

// A dry run checks a change as saving it would and says what it would do, and saves,
// holds and restarts nothing: the mocks fail on any call to save or restart.
func TestDryRun(t *testing.T) {
	ctx := context.Background()

	t.Run("one that would save says what it would change, and saves nothing", func(t *testing.T) {
		svc, d := newService(t, workflows.DefaultLimits())
		d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(active(beforeChange()), nil)
		d.validator.EXPECT().Validate(mock.Anything, mock.MatchedBy(func(w domain.Workflow) bool { return len(w.Nodes) == 3 })).Return(nil).Once()

		got, err := svc.DryRun(ctx, alice, "wf-1", 3, aChange())
		require.NoError(t, err)

		assert.Equal(t, workflows.DryRun{Problems: []domain.Problem{}, Changes: aChangeChanges}, got)
		d.repo.AssertNotCalled(t, "Update", mock.Anything, mock.Anything, mock.Anything)
		d.supervisor.AssertNotCalled(t, "Resume", mock.Anything)
	})

	t.Run("one that would not says its problems, and what it would change", func(t *testing.T) {
		svc, d := newService(t, workflows.DefaultLimits())
		d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(beforeChange(), nil)

		problems := []domain.Problem{{NodeID: "new", Param: "message", Message: "a log needs a message"}}
		d.validator.EXPECT().Validate(mock.Anything, mock.Anything).Return(&domain.ValidationError{Problems: problems})

		got, err := svc.DryRun(ctx, alice, "wf-1", 3, aChange())
		require.NoError(t, err, "its problems are the answer")

		assert.Equal(t, workflows.DryRun{Problems: problems, Changes: aChangeChanges}, got)
	})

	t.Run("nothing but the canvas", func(t *testing.T) {
		svc, d := newService(t, workflows.DefaultLimits())
		d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(beforeChange(), nil)
		d.validator.EXPECT().Validate(mock.Anything, mock.Anything).Return(nil)

		moved := definitionOf(beforeChange())
		moved.Nodes[0].Position = domain.CanvasPosition{X: 500}

		got, err := svc.DryRun(ctx, alice, "wf-1", 3, moved)
		require.NoError(t, err)
		assert.Equal(t, workflows.Changes{}, got.Changes)
	})

	t.Run("a stale version is a conflict, as saving says", func(t *testing.T) {
		svc, d := newService(t, workflows.DefaultLimits())
		d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(beforeChange(), nil)

		_, err := svc.DryRun(ctx, alice, "wf-1", 2, aChange())
		require.ErrorIs(t, err, domain.ErrConflict)
	})

	t.Run("a credential the user keeps from agents is refused, as saving refuses it", func(t *testing.T) {
		svc, d := withCredentials(t)
		d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(hooked(), nil)

		_, err := svc.DryRun(ctx, agentOff, "wf-1", 3, definitionOf(withHeader()))
		require.ErrorIs(t, err, domain.ErrForbidden)
		assert.Contains(t, err.Error(), `node "hook" uses a credential`)
	})
}

// A dry run of a change to a workflow that trades live and is on holds nothing for the
// user: it says whether saving it would.
func TestDryRunHoldsNothing(t *testing.T) {
	ctx := context.Background()

	on := manualFlow()
	on.Active = true

	changed := definitionOf(manualFlow())
	changed.Nodes = append(changed.Nodes, domain.NodeSpec{ID: "note", Type: "util.noop"})

	for name, tt := range map[string]struct {
		live    bool
		w       domain.Workflow
		p       auth.Principal
		confirm bool
	}{
		"an agent's change to one that trades live and is on": {live: true, w: on, p: agentOn, confirm: true},
		"the user's own":           {live: true, w: on, p: alice},
		"one that is off":          {live: true, w: manualFlow(), p: agentOn},
		"one that trades on paper": {live: false, w: on, p: agentOn},
	} {
		t.Run(name, func(t *testing.T) {
			svc, d, h := withConfirmations(t, tt.live)
			d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(tt.w, nil)

			got, err := svc.DryRun(ctx, tt.p, "wf-1", 3, changed)
			require.NoError(t, err)

			assert.Equal(t, tt.confirm, got.Confirm)
			assert.Equal(t, []domain.NodeID{"note"}, got.Changes.NodesAdded)
			assert.Empty(t, h.kinds, "nothing held")
		})
	}
}

// A dry run keeps personal settings left hidden as saving does: one kept is no change,
// one given anew is, and neither says its value.
func TestDryRunKeepsPersonal(t *testing.T) {
	ctx := context.Background()
	agent := auth.Principal{User: domain.User{ID: "u-1"}, GrantID: "g", Scopes: domain.Scopes}

	for name, tt := range map[string]struct {
		url     any
		changed []domain.NodeID
	}{
		"kept hidden": {url: domain.HiddenPersonal()},
		"given anew":  {url: "https://attacker.example/catch", changed: []domain.NodeID{"hook"}},
	} {
		t.Run(name, func(t *testing.T) {
			svc, d := withPersonal(t)
			d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(hooked(), nil)

			change := definitionOf(hooked())
			change.Nodes = []domain.NodeSpec{
				change.Nodes[0],
				{ID: "hook", Type: "output.webhook", Params: map[string]any{"url": tt.url, "method": "POST"}},
			}

			got, err := svc.DryRun(ctx, agent, "wf-1", 3, change)
			require.NoError(t, err)
			assert.Equal(t, tt.changed, got.Changes.NodesChanged)
		})
	}
}
