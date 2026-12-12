package ports

import (
	"context"
	"encoding/json"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// CodeCompiler turns user TypeScript into a script for a CodeRunner. The code may import
// only the SDK. Code that does not compile is a *domain.CodeError with its problems.
type CodeCompiler interface {
	Compile(ctx context.Context, source string) (CompiledCode, error)
	// CompileWorkflow compiles workflow code (D74), which may import the builder,
	// @polythought/workflow, too.
	CompileWorkflow(ctx context.Context, source string) (CompiledCode, error)
	// CompileExpression turns one TypeScript expression, as in {{ }}, into JavaScript.
	CompileExpression(ctx context.Context, expr string) (string, error)
}

// CompiledCode is a script that puts the module's exports in a global object.
type CompiledCode struct {
	Script  string
	Exports string // the global the exports go in
	Hash    string // of the source

	// Invoke is what a CodeJob of the code names as its entry. For code nodes, the SDK's
	// function that calls an export with a CodeInvocation as the input; for workflow
	// code, a function that returns its default export.
	Invoke string
}

// CodeInvocation is the input of CompiledCode.Invoke: an export of the code to call, with
// its arguments, after which comes the context the SDK makes of Context. With Each, the
// export is called once for every element of the first argument, and the output is a
// CodeOutcome for each.
type CodeInvocation struct {
	Exports string      `json:"exports"`
	Export  string      `json:"export"`
	Args    []any       `json:"args"`
	Each    bool        `json:"each,omitempty"`
	Context CodeContext `json:"context"`
}

// CodeOutcome is what one call gave, called once for each element: its value, or what it
// threw.
type CodeOutcome struct {
	Value json.RawMessage `json:"value"`
	Error *string         `json:"error,omitempty"`
}

// CodeCaller calls an export of a user's code, with the SDK and its data requests for the
// owner. Code that fails to compile or to run is a *domain.CodeError.
type CodeCaller interface {
	Call(ctx context.Context, c CodeCall) (CodeResult, error)
}

// CodeCall is one call of an export of some code.
type CodeCall struct {
	Owner     domain.UserID // whose data the SDK reaches
	Source    string        // TypeScript
	Export    string        // the function to call, like "run"
	Args      []any         // its arguments, before the context
	Each      bool          // call it once for each element of Args[0]; see CodeInvocation
	Params    map[string]any
	Execution CodeExecution
	Limits    CodeLimits // zero: the configured ones
}

// CodeContext is what the SDK's context holds.
type CodeContext struct {
	Params    map[string]any `json:"params"`
	Execution CodeExecution  `json:"execution"`
}

type CodeExecution struct {
	ID         string    `json:"id"`
	WorkflowID string    `json:"workflowId"`
	StartedAt  time.Time `json:"startedAt"`
}

// Entry is what a CodeJob calls to run the export named name.
func (c CompiledCode) Entry(name string) string {
	return c.Exports + "." + name
}

// CodeRunner runs user JavaScript in a sandbox: no files, network or environment, only
// the host calls the job answers. Code that fails, by throwing or going past a limit, is
// a *domain.CodeError; the logs come back either way.
type CodeRunner interface {
	Run(ctx context.Context, job CodeJob) (CodeResult, error)
}

// CodeRunners is where user code runs (D352), in the server's process or in runner
// processes, and how those are.
type CodeRunners struct {
	InRunners bool
	Size      int // runner processes
	Running   int // of them, running now: one that stopped starts again with the next run
	Sandboxed bool
	Why       string // why they are not sandboxed, when they are not
	Restarts  int    // runners started again since the server started
	LastError string // why one last stopped
	Failed    string // why they would not start, failing every run (D358)
}

type CodeJob struct {
	// Source is a script that defines the function Entry names, as a name at its top
	// level or a path of names from one, like exports.run. Run calls it with Input and
	// waits for the promise it may return.
	Source string
	Entry  string
	Input  json.RawMessage
	Host   CodeHost // nil: the code has no host calls
	Limits CodeLimits
	// Clock is the time of day the code's Date starts from, going on as the run does: a
	// backtest's simulated time. Zero for the real time.
	Clock time.Time
}

// CodeHost answers the code's host calls, its only way out of the sandbox. An error goes
// back to the code, thrown.
type CodeHost func(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error)

// CodeLimits bound one run. Zero means the runner's default.
type CodeLimits struct {
	Memory    int64         // bytes the engine may allocate
	Time      time.Duration // in all, host calls included
	Output    int           // bytes of the result, as JSON
	HostCalls int
}

type CodeResult struct {
	Output    json.RawMessage // what the entry function returned, as JSON; null for nothing
	Logs      []CodeLog
	HostCalls int
}

// CodeLog is a line the code wrote to its console.
type CodeLog struct {
	Level string // log, info, warn or error
	Text  string
}

// CodeFile is a file of type declarations, by its path in the package an editor loads.
type CodeFile struct {
	Path    string
	Content string
}

type (
	codeOwnerKey struct{}
	userKey      struct{}
)

// WithUser says whose work runs under ctx, a workflow's owner's or an agent's user's, for
// each user's fair share of what all share, such as the Polymarket APIs' budgets (A11).
func WithUser(ctx context.Context, user domain.UserID) context.Context {
	return context.WithValue(ctx, userKey{}, user)
}

// UserOf is whose work runs under ctx, or "" when nobody said.
func UserOf(ctx context.Context) domain.UserID {
	user, _ := ctx.Value(userKey{}).(domain.UserID)

	return user
}

// WithCodeOwner says whose code runs under ctx, for the runner's fair share of its slots
// (R12).
func WithCodeOwner(ctx context.Context, owner domain.UserID) context.Context {
	return context.WithValue(ctx, codeOwnerKey{}, owner)
}

// CodeOwner is whose code runs under ctx, or "" when nobody said.
func CodeOwner(ctx context.Context) domain.UserID {
	owner, _ := ctx.Value(codeOwnerKey{}).(domain.UserID)

	return owner
}
