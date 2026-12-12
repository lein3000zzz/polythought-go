package triggers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/shape"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

const WebhookType = "trigger.webhook"

var _ engine.Trigger = (*Webhook)(nil)

// Webhook starts its workflow for each call to its secret address (D439), one run after
// another: the call's body and query on the item, the run taking the ID the caller was
// given.
type Webhook struct {
	inbox ports.HookInbox
}

func NewWebhook(inbox ports.HookInbox) *Webhook {
	return &Webhook{inbox: inbox}
}

func (*Webhook) Type() engine.NodeType {
	return engine.NodeType{
		Name:  WebhookType,
		Label: "Inbound webhook",
		Description: "Starts the workflow when a service calls its secret address with a POST, the call's body and " +
			"query on the item. The address is in the node's settings once the workflow is saved. Agents and API tokens " +
			"read it too, where you let them see personal settings.",
		Outputs: []string{engine.DefaultPort},
		Items: shape.Own(
			engine.Field{Name: "body", Kind: engine.FieldAny, Description: "The call's body: what its JSON holds, read, or else its text; null for none."},
			engine.Field{
				Name: "query", Kind: engine.FieldAny,
				Description: "The address's query, by name: ?city=nyc is query.city; a name given more than once, a list.",
			},
			shape.Time("receivedAt", "When the call came."),
		),
	}
}

// Start takes the calls until ctx is done, each a run, the next once it ends.
func (h *Webhook) Start(ctx context.Context, tc engine.TriggerContext, emit engine.Emit) error {
	calls, cancel := h.inbox.Listen(tc.WorkflowID, tc.NodeID)
	defer cancel()

	for {
		select {
		case <-ctx.Done():
			return nil
		case c, ok := <-calls:
			if !ok {
				return nil
			}

			_ = emit(engine.WithExecutionID(ctx, c.Execution), WebhookOutput(c))
		}
	}
}

// WebhookOutput is what the trigger emits for a call.
func WebhookOutput(c ports.HookCall) engine.Ports {
	query := c.Query
	if query == nil {
		query = map[string]any{}
	}

	return engine.Ports{engine.DefaultPort: {{JSON: map[string]any{"body": c.Body, "query": query, "receivedAt": c.At.UTC()}}}}
}

// WebhookCall is a call as the trigger takes it, whether it came to the secret address or
// a run by hand imitates one: its body and query read, at the time it came.
func WebhookCall(body []byte, query map[string][]string, at time.Time) (ports.HookCall, error) {
	read, err := bodyOf(body)
	if err != nil {
		return ports.HookCall{}, err
	}

	return ports.HookCall{Body: read, Query: queryOf(query), At: at}, nil
}

// bodyOf is a call's body: its JSON, read, numbers exact; else its text; nil for none.
func bodyOf(raw []byte) (any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var v any
	if err := dec.Decode(&v); err == nil && !dec.More() {
		return v, nil
	}

	if utf8.Valid(raw) {
		return string(raw), nil
	}

	return nil, fmt.Errorf("%w: the body is neither JSON nor text", domain.ErrInvalidInput)
}

// queryOf is the query by name: a value, or the values in a list.
func queryOf(q map[string][]string) map[string]any {
	out := make(map[string]any, len(q))

	for name, values := range q {
		switch len(values) {
		case 0:
			out[name] = ""
		case 1:
			out[name] = values[0]
		default:
			list := make([]any, len(values))
			for i, v := range values {
				list[i] = v
			}

			out[name] = list
		}
	}

	return out
}
