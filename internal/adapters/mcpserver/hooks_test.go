package mcpserver_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/mcpserver"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/hooks"
)

// hooked is a workflow started by two Inbound webhooks: in, with an address, and late,
// removed from the saved workflow since it was read.
var hooked = domain.Workflow{
	ID: "wf-h", OwnerID: "u-1", Name: "Alerts", Version: 1, UpdatedAt: at,
	Nodes: []domain.NodeSpec{
		{ID: "in", Type: triggers.WebhookType},
		{ID: "late", Type: triggers.WebhookType},
		{ID: "log", Type: "output.log", Params: map[string]any{"message": "{{ body }}"}},
	},
	Connections: []domain.Connection{
		{From: "in", FromPort: "main", To: "log", ToPort: "main"},
		{From: "late", FromPort: "main", To: "log", ToPort: "main"},
	},
}

type hookedWorkflows struct{ workflows }

func (w hookedWorkflows) Get(ctx context.Context, p auth.Principal, id domain.WorkflowID) (domain.Workflow, error) {
	if id == hooked.ID {
		return hooked, nil
	}

	return w.workflows.Get(ctx, p, id)
}

// addresses answers as the hooks service does: a token or an agent whose user does not
// let it see personal settings is refused.
type addresses struct {
	mu      sync.Mutex
	asked   []domain.NodeID
	off     bool
	broken  bool
	address hooks.Address
}

func (a *addresses) Address(_ context.Context, p auth.Principal, w domain.WorkflowID, n domain.NodeID) (hooks.Address, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.asked = append(a.asked, n)

	if err := p.NeedPersonal(); err != nil {
		return hooks.Address{}, err
	}

	switch {
	case w != hooked.ID || n == "late":
		return hooks.Address{}, domain.ErrNotFound
	case a.broken:
		return hooks.Address{}, errors.New("hooks: open the secret: boom")
	}

	out := a.address
	out.Enabled = !a.off

	return out, nil
}

func (a *addresses) askedFor() []domain.NodeID {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.asked
}

// hookReader is an agent of u's with scopes, against a server whose get_workflow gives
// hooked's addresses from a.
func hookReader(t *testing.T, u domain.User, a *addresses, scopes ...domain.Scope) *mcp.ClientSession {
	t.Helper()

	d := deps(u, &trades{}, scopes)
	d.Workflows = hookedWorkflows{}

	if a != nil {
		d.Hooks = a
	}

	return connect(t, d)
}

func hooksIn(t *testing.T, got map[string]any) map[string]map[string]any {
	t.Helper()

	list, ok := got["hooks"].([]any)
	require.True(t, ok, "hooks: %v", got)

	out := map[string]map[string]any{}
	for _, h := range list {
		m := h.(map[string]any)
		out[m["node"].(string)] = m
	}

	return out
}

func TestGetWorkflowHooks(t *testing.T) {
	sees := alice
	sees.Agents.SeePersonal = true

	listening := hooks.Address{URL: publicURL + "/hooks/s3cr3t", Enabled: true, Listening: true}

	t.Run("where the user lets agents see personal settings, the address", func(t *testing.T) {
		a := &addresses{address: listening}
		agent := hookReader(t, sees, a, domain.ScopeRead)

		for _, format := range []string{"json", "typescript"} {
			got, errText := call(t, agent, "get_workflow", map[string]any{"id": "wf-h", "format": format})
			require.Empty(t, errText)

			h := hooksIn(t, got)
			assert.Equal(t, map[string]any{"node": "in", "url": publicURL + "/hooks/s3cr3t", "enabled": true, "listening": true}, h["in"], format)
			assert.Equal(t, map[string]any{"node": "late", "note": "It has no address until the workflow is saved with it: save it, then get_workflow gives the address."}, h["late"],
				"no address before the workflow is saved with it")
		}
	})

	t.Run("what it needs before it takes calls", func(t *testing.T) {
		idle := listening
		idle.Listening = false

		got, _ := call(t, hookReader(t, sees, &addresses{address: idle}, domain.ScopeRead), "get_workflow", map[string]any{"id": "wf-h"})
		h := hooksIn(t, got)["in"]
		assert.Equal(t, false, h["listening"])
		assert.Contains(t, h["note"], "Switch the workflow on")

		got, _ = call(t, hookReader(t, sees, &addresses{address: idle, off: true}, domain.ScopeRead), "get_workflow", map[string]any{"id": "wf-h"})
		h = hooksIn(t, got)["in"]
		assert.Equal(t, false, h["enabled"])
		assert.Contains(t, h["note"], "an admin turns them on")
	})

	t.Run("otherwise hidden as personal settings are, with how to see it, and never made", func(t *testing.T) {
		a := &addresses{address: listening}

		got, errText := call(t, hookReader(t, alice, a, domain.Scopes...), "get_workflow", map[string]any{"id": "wf-h"})
		require.Empty(t, errText)

		for _, node := range []string{"in", "late"} {
			h := hooksIn(t, got)[node]
			assert.Equal(t, map[string]any{"$personal": "hidden"}, h["url"])
			assert.Contains(t, h["note"], "Settings, Connected agents")
			assert.NotContains(t, h, "enabled")
			assert.NotContains(t, h, "listening")
		}

		assert.Empty(t, a.askedFor(), "the hooks service was not asked, so made no address")
	})

	t.Run("an address that cannot be read leaves the rest of the workflow", func(t *testing.T) {
		got, errText := call(t, hookReader(t, sees, &addresses{address: listening, broken: true}, domain.ScopeRead), "get_workflow", map[string]any{"id": "wf-h"})
		require.Empty(t, errText)
		assert.NotNil(t, got["workflow"])

		h := hooksIn(t, got)["in"]
		assert.NotContains(t, h, "url")
		assert.Contains(t, h["note"], "could not be read")
	})

	t.Run("none for a workflow without one, or a server without hooks", func(t *testing.T) {
		got, _ := call(t, hookReader(t, sees, &addresses{address: listening}, domain.ScopeRead), "get_workflow", map[string]any{"id": "wf-1"})
		assert.NotContains(t, got, "hooks")

		got, _ = call(t, hookReader(t, sees, nil, domain.ScopeRead), "get_workflow", map[string]any{"id": "wf-h"})
		assert.NotContains(t, got, "hooks")
	})

	// Renewing is the user's, at a browser: no tool does it, whatever the agent may.
	t.Run("never renewed by an agent", func(t *testing.T) {
		d := deps(sees, &trades{}, domain.Scopes)
		d.Workflows, d.Hooks = hookedWorkflows{}, &addresses{address: listening}
		d.Edit, d.Code = &editing{}, &editing{}

		tools, err := connect(t, d).ListTools(context.Background(), nil)
		require.NoError(t, err)

		for _, tool := range tools.Tools {
			assert.NotContains(t, strings.ToLower(tool.Name), "renew", tool.Name)
			assert.NotContains(t, strings.ToLower(tool.Name), "hook", tool.Name)
		}

		var _ mcpserver.Hooks = (*addresses)(nil) // reading is all a server's Hooks do
	})
}
