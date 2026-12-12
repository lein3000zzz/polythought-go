package ports

import (
	"context"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// MaxRemembered is the most entries one node remembers (D138): past it the oldest go
// first.
const MaxRemembered = 10_000

// NodeMemory keeps what nodes remember across runs and restarts (D121): per workflow
// node, entries of a key and a member, with when they were remembered, each until it
// expires. A node's memory outlives changes to its settings (D139), not the node or its
// workflow.
type NodeMemory interface {
	// Remember records keys for a node at now, until expires, and returns those it did
	// not hold yet, or held expired, in the order given. A key given twice counts once.
	// Past MaxRemembered the oldest are forgotten.
	Remember(ctx context.Context, wf domain.WorkflowID, node domain.NodeID, keys []string, now, expires time.Time) ([]string, error)

	// Admit lets members in under key, as many as keep it within limit entries
	// remembered after since, and remembers them at now until expires. It returns those
	// let in, the first ones given; two calls at once count each other's.
	Admit(ctx context.Context, wf domain.WorkflowID, node domain.NodeID, key string, members []string, limit int, since, now, expires time.Time) ([]string, error)

	// Gather remembers member under key at now until expires, again if it was there, and
	// says how many members the key holds remembered after since, it among them; two
	// calls at once count each other's.
	Gather(ctx context.Context, wf domain.WorkflowID, node domain.NodeID, key, member string, since, now, expires time.Time) (int, error)

	// Count is how many entries a node remembers at now.
	Count(ctx context.Context, wf domain.WorkflowID, node domain.NodeID, now time.Time) (int, error)

	// Forget clears what a node remembers.
	Forget(ctx context.Context, wf domain.WorkflowID, node domain.NodeID) error

	// ForgetOthers clears what the workflow's nodes not in keep remember: they are gone.
	ForgetOthers(ctx context.Context, wf domain.WorkflowID, keep []domain.NodeID) error

	// Sweep forgets every key expired at now, and says how many.
	Sweep(ctx context.Context, now time.Time) (int, error)

	// AdmitClaims is Admit for claims of one node's key, each a member of its own ID,
	// remembered at its At until its Until: those let in are pending, held by run. Pending
	// entries count toward the limit whenever they were remembered. It returns the IDs of
	// those let in, the first ones given.
	AdmitClaims(ctx context.Context, run domain.ExecutionID, claims []domain.Claim, limit int, since, now time.Time) ([]domain.ClaimID, error)

	// RememberClaims is Remember for claims, each of its own key, remembered at its At until
	// its Until: those whose key was not held, or held expired, are pending, held by run. A
	// pending key is held. It returns their IDs, in the order given; a key given twice
	// counts once.
	RememberClaims(ctx context.Context, run domain.ExecutionID, claims []domain.Claim) ([]domain.ClaimID, error)

	ClaimMemory
}

// ClaimMemory keeps the pending entries of a Throttle or Only new that counts an item only
// once an order placed for it fills (see domain.Claim). A pending entry counts as any
// other, and is neither swept nor trimmed. The run that made it holds it until the run
// ends; after that only the orders placed for the item do, which the trading service
// follows, committing or releasing it.
type ClaimMemory interface {
	// Commit counts the pending entries of claims for good, as of at, when an order of
	// their items filled: each is remembered from at for as long as it was to be from when
	// it passed. Their run no longer holds them. Those gone stay gone; those counted
	// already stay as they are, so a claim counts once.
	Commit(ctx context.Context, ids []domain.ClaimID, at time.Time) error

	// Release forgets the pending entries of claims that no run holds.
	Release(ctx context.Context, ids []domain.ClaimID) error

	// EndRun lets go of the pending entries run holds, and returns their claims, for the
	// caller to release those no order holds.
	EndRun(ctx context.Context, run domain.ExecutionID) ([]domain.ClaimID, error)

	// Orphans lets go of the pending entries held by runs that are not waiting, and returns
	// every pending claim no run holds. It is for a start, when no run is under way: a
	// waiting run's entries stay its own until it resumes and ends.
	Orphans(ctx context.Context) ([]domain.ClaimID, error)
}

// RunEnds hears that a run ended for good, not one that waits: its claims are then held
// only by the orders placed for their items.
type RunEnds interface {
	RunEnded(ctx context.Context, workflow domain.WorkflowID, run domain.ExecutionID)
}
