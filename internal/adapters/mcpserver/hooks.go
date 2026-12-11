package mcpserver

import (
	"context"
	"errors"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/hooks"
)

// Hooks are the Inbound webhook triggers' secret addresses: the hooks service. It makes one
// the first time it is asked for, and refuses a token or an agent whose user does not let
// them see personal settings. Agents only read them: renewing one is the user's, at a
// browser.
type Hooks interface {
	Address(ctx context.Context, p auth.Principal, workflow domain.WorkflowID, node domain.NodeID) (hooks.Address, error)
}

// hookOut is an Inbound webhook trigger's address, as get_workflow gives it.
type hookOut struct {
	Node string `json:"node" jsonschema:"the Inbound webhook trigger's node ID"`
	// URL is the address, or domain.HiddenPersonal where the caller may not see it.
	URL       any    `json:"url,omitempty" jsonschema:"its secret address: a POST to it starts the workflow, for whoever has it, so share it only where the user says. {\"$personal\": \"hidden\"} where the user has not let agents see personal settings; absent where it has none"`
	Enabled   *bool  `json:"enabled,omitempty" jsonschema:"an admin lets inbound webhooks take calls on this instance; while not, a call gets 503"`
	Listening *bool  `json:"listening,omitempty" jsonschema:"the workflow is on and takes calls at the address now; while not, a call gets 409"`
	Note      string `json:"note,omitempty" jsonschema:"why the address is hidden or missing, or what it needs before it takes calls"`
}

const (
	hookHidden = "Hidden: whoever has the address can start the workflow, and the user has not let agents see personal " +
		"settings. They can turn on Agents and tokens see personal settings at a browser, in Settings, Connected agents. " +
		"run_workflow tries the workflow without the address."
	hookUnsaved = "It has no address until the workflow is saved with it: save it, then get_workflow gives the address."
	hookOff     = "Inbound webhooks are off on this instance: an admin turns them on under Config, Workflows. Until then a " +
		"call gets 503."
	hookIdle    = "Switch the workflow on to take calls: until then a call gets 409."
	hookUnknown = "Its address could not be read just now: ask again."
)

// hooksOf are the addresses of w's Inbound webhook triggers, as saved, for p: each made
// the first time it is asked for, and hidden where p may not see personal settings.
func (s *Server) hooksOf(ctx context.Context, p auth.Principal, w domain.Workflow) []hookOut {
	if s.hooks == nil {
		return nil
	}

	var out []hookOut

	for _, n := range w.Nodes {
		if n.Type == triggers.WebhookType {
			out = append(out, s.hookOf(ctx, p, w.ID, n.ID))
		}
	}

	return out
}

func (s *Server) hookOf(ctx context.Context, p auth.Principal, workflow domain.WorkflowID, node domain.NodeID) hookOut {
	h := hookOut{Node: string(node)}

	if !p.SeesPersonal() {
		h.URL, h.Note = domain.HiddenPersonal(), hookHidden
		return h
	}

	a, err := s.hooks.Address(ctx, p, workflow, node)

	switch {
	case errors.Is(err, domain.ErrForbidden):
		h.URL, h.Note = domain.HiddenPersonal(), hookHidden
		return h
	case errors.Is(err, domain.ErrNotFound):
		// Removed or not yet saved since the workflow was read.
		h.Note = hookUnsaved
		return h
	case err != nil:
		// The rest of the workflow is still worth giving.
		s.log.Warn(ctx, "Hook address not read", "workflow_id", workflow, "node_id", node, logging.Err(err))
		h.Note = hookUnknown

		return h
	}

	h.URL, h.Enabled, h.Listening = a.URL, &a.Enabled, &a.Listening

	switch {
	case !a.Enabled:
		h.Note = hookOff
	case !a.Listening:
		h.Note = hookIdle
	}

	return h
}
