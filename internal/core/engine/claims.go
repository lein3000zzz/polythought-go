package engine

import (
	"context"
	"slices"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// Claims ride with items (see Item.Claims): each item a node sends takes those of the
// items it came from, as its Source names them, so a claim reaches the node that places
// the item's order through any node in between that says where its items came from. A
// node that makes its items anew, naming no source, drops them: a code node's transform,
// say.

// WithRunEnds tells r of each run that ends for good, once it is recorded: not one that
// waits, nor a test run. The claims it made are then held only by the orders placed for
// their items.
func WithRunEnds(r ports.RunEnds) ExecutorOption {
	return func(e *Executor) { e.runEnds = r }
}

// carryClaims gives each item of out the claims of the items of in its Source names,
// besides its own. Items that share their claims with others are never written to.
func carryClaims(out, in Ports) Ports {
	for port, items := range out {
		copied := false

		for i, it := range items {
			claims := it.Claims

			for _, ref := range it.Source {
				from := in[ref.Port]
				if ref.Index >= 0 && ref.Index < len(from) {
					claims = domain.MergeClaims(claims, from[ref.Index].Claims)
				}
			}

			if len(claims) == len(it.Claims) {
				continue
			}

			if !copied { // the node may have sent on a slice it was given
				items, copied = slices.Clone(items), true
				out[port] = items
			}

			items[i].Claims = claims
		}
	}

	return out
}

// runEnded tells the listener of a run that ended for good: not a test run.
func (e *Executor) runEnded(ctx context.Context, x *execution) {
	if e.runEnds == nil || x.sandbox != nil || !x.exec.Status.Terminal() {
		return
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	e.runEnds.RunEnded(ctx, x.workflow.ID, x.exec.ID)
}
