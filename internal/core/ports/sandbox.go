package ports

import (
	"context"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// Sandbox is where a run that must change nothing real does what it would: a test run's,
// and later a backtest's. Its orders go to a paper account of its own, what it would send
// is kept instead of sent, what its nodes remember is its own. Nodes do not see it: the
// ports they act through look for it under their context, and act on it instead.
type Sandbox interface {
	// Capture keeps what the run would have sent.
	Capture(s domain.Sent)

	// Note keeps something the run did otherwise than a real run would, at a node.
	Note(node domain.NodeID, text string)

	// Answer is what was given before the run to answer a node that asks, as the payload
	// a real answer would resume it with: to a question, or to a task for the owner's
	// agents. Given is false when nothing was; the error is for an answer that does not
	// fit what is asked.
	Answer(node domain.NodeID, q *WaitQuestion, t *WaitTask) (payload map[string]any, given bool, err error)

	// Report is what the run did instead of acting, for its execution's record.
	Report(ctx context.Context) *domain.TestRun
}

type (
	sandboxKey struct{}
	nodeKey    struct{}
)

// WithSandbox runs what goes under ctx in sb: nothing it does changes anything real.
func WithSandbox(ctx context.Context, sb Sandbox) context.Context {
	return context.WithValue(ctx, sandboxKey{}, sb)
}

// SandboxOf is the sandbox a run under ctx goes in, or nil for a real run.
func SandboxOf(ctx context.Context) Sandbox {
	sb, _ := ctx.Value(sandboxKey{}).(Sandbox)

	return sb
}

// AtNode says the work under ctx is the node's, so a sandbox knows which node did what it
// keeps.
func AtNode(ctx context.Context, node domain.NodeID) context.Context {
	return context.WithValue(ctx, nodeKey{}, node)
}

// NodeAt is the node whose work goes under ctx, or "" when nobody said.
func NodeAt(ctx context.Context) domain.NodeID {
	node, _ := ctx.Value(nodeKey{}).(domain.NodeID)

	return node
}
