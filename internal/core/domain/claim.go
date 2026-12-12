package domain

import (
	"slices"
	"time"
)

// ClaimID names a claim: the member of its Throttle entry, too.
type ClaimID string

// ClaimState is where an order's claim stands.
type ClaimState string

const (
	// ClaimPending: the order may still fill. Its entry counts meanwhile, as pending.
	ClaimPending ClaimState = "pending"
	// ClaimCounted: an order of the item filled, at least in part, so its entry stays.
	ClaimCounted ClaimState = "counted"
	// ClaimReleased: the order ended with nothing filled, so it counts nothing.
	ClaimReleased ClaimState = "released"
)

// Claim is the place an item took in a Throttle's or an Only new's memory as it passed,
// when the node counts only items whose orders fill. The entry is pending until an order
// placed for the item fills, which counts it, even a resting order hours later. Once
// neither the run that made it nor an order of it may still fill, it is released: the
// node forgets it. Claims ride with the item through the nodes after it, and the orders
// placed for it keep them.
type Claim struct {
	ID         ClaimID    `json:"id"`
	WorkflowID WorkflowID `json:"workflowId"`
	NodeID     NodeID     `json:"nodeId"`
	Key        string     `json:"key"`   // what the node counts it under; empty for all together
	At         time.Time  `json:"at"`    // when the item passed
	Until      time.Time  `json:"until"` // when its entry expires
	State      ClaimState `json:"state,omitempty"`
}

// MergeClaims is a with those of b it does not have, by ID; a itself when b adds none,
// so items that share a slice never write to it.
func MergeClaims(a, b []Claim) []Claim {
	out := a

	for _, c := range b {
		if slices.ContainsFunc(out, func(have Claim) bool { return have.ID == c.ID }) {
			continue
		}

		if len(out) == len(a) {
			out = slices.Clone(a)
		}

		out = append(out, c)
	}

	return out
}

// ClaimIDs are the IDs of claims in state, or all of them for an empty state.
func ClaimIDs(claims []Claim, state ClaimState) []ClaimID {
	var out []ClaimID

	for _, c := range claims {
		if state == "" || c.State == state {
			out = append(out, c.ID)
		}
	}

	return out
}
