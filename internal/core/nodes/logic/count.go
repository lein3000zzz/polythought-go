package logic

import (
	"fmt"

	"github.com/lein3000zzz/polythought-go/internal/core/engine"
)

// When Throttle and Only new count an item: as it passes, or once an order placed for it
// fills (see domain.Claim).
const (
	CountPassed = "passed"
	CountFilled = "filled"
)

// countParam is the setting that says which.
func countParam(what string) engine.ParamSpec {
	return engine.ParamSpec{
		Name: "count", Label: "Count", Kind: engine.ParamString, Default: CountPassed,
		Options: []string{CountPassed, CountFilled},
		Description: "passed: an item " + what + " as it passes. filled: the node only checks, and an item " + what +
			" once an order placed for it fills, even a resting order that fills hours later. An item whose order is " +
			"refused, or ends with nothing filled, does not count. While its order may still fill, the item counts " +
			"as pending, so a burst of orders cannot get past the node. Place order and Place orders keep the count " +
			"for the items they place; a node in between that makes its items anew, such as a code node's transform, " +
			"loses it, and then nothing counts.",
	}
}

// filled reads the count setting: whether the node counts items once their orders fill.
func filled(p engine.Params) (bool, error) {
	count, err := p.String("count")
	if err != nil {
		return false, err
	}

	switch count {
	case CountPassed, "":
		return false, nil
	case CountFilled:
		return true, nil
	}

	return false, fmt.Errorf("%w %q: %s or %s, not %q", engine.ErrInvalidParam, "count", CountPassed, CountFilled, count)
}

// logPending notes on the node's run how many items passed pending a fill.
func logPending(rc engine.RunContext, n int) {
	if n == 0 || rc.Log == nil {
		return
	}

	items := "items"
	if n == 1 {
		items = "item"
	}

	rc.Log("info", fmt.Sprintf("%d %s passed pending a fill: each counts once an order placed for it fills.", n, items))
}
