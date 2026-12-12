package testruns_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/logic"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/trading"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
	"github.com/lein3000zzz/polythought-go/internal/core/services/testruns"
)

const copied = "0x5f3c00000000000000000000000000000000a1b2"

// copying is a copy trader's workflow: a Throttle that counts fills, then the nodes a copy
// goes through on its way to its order.
func copying() domain.Workflow {
	main := engine.DefaultPort
	nodes := []domain.NodeSpec{
		{ID: "manual", Type: triggers.ManualType},
		{ID: "throttle", Type: logic.ThrottleType, Params: map[string]any{
			"limit": 1, "per": "24h", "field": "trader.address", "count": logic.CountFilled,
		}},
		{ID: "buys", Type: logic.IfType, Params: map[string]any{"field": "side", "operator": "is", "value": "buy"}},
		{ID: "big", Type: logic.FilterType, Params: map[string]any{"field": "dollars", "operator": "gt", "value": "5"}},
		{ID: "size", Type: trading.CopySizeType, Params: map[string]any{"sizing": trading.SizeFixed, "dollars": "4"}},
		{ID: "guard", Type: trading.RiskGuardType, Params: map[string]any{"maxPerCopy": "100"}},
		{ID: "once", Type: logic.MergeType, Params: map[string]any{"mode": engine.MergeEither, "field": "txHash"}},
		{ID: "buy", Type: trading.PlaceOrderType, Params: map[string]any{"from": trading.FromCopy}},
	}

	w := domain.Workflow{ID: "wf", OwnerID: "u1", Name: "Copy", Nodes: nodes}
	link := func(from domain.NodeID, fromPort string, to domain.NodeID, toPort string) {
		w.Connections = append(w.Connections, domain.Connection{From: from, FromPort: fromPort, To: to, ToPort: toPort})
	}

	link("manual", main, "throttle", main)
	link("throttle", main, "buys", main)
	link("buys", logic.PortTrue, "big", main)
	link("big", main, "size", main)
	link("size", main, "guard", main)
	link("guard", main, "once", logic.PortA)
	link("once", main, "buy", main)

	return w
}

// trade is the trader's buy, as Wallet activity has it.
func trade(tx string) map[string]any {
	return map[string]any{
		"txHash": tx, "side": "buy", "tokenId": "t1", "marketId": "m1", "price": "0.42", "dollars": "42", "shares": "100",
		"trader": map[string]any{"address": copied, "label": "Alice"},
	}
}

func trades(txs ...string) engine.Ports {
	out := engine.Ports{}
	for _, tx := range txs {
		out.Add(engine.DefaultPort, engine.Item{JSON: trade(tx)})
	}

	return out
}

// The claim of a Throttle that counts fills rides from it to the order its item places,
// through If, Filter, Copy sizing, Risk guard and Merge.
func TestClaimsReachTheOrder(t *testing.T) {
	w := newWorld(t)

	res, err := w.executor.Execute(context.Background(), copying(), "manual", trades("0xa", "0xb"))
	require.NoError(t, err)
	require.Equal(t, domain.ExecutionSucceeded, res.Execution.Status, res.Execution.Error)

	r := w.real
	require.Len(t, r.orders, 1, "the second copy of Alice waits on the first")
	require.Len(t, r.orders[0].Claims, 1)

	c := r.orders[0].Claims[0]
	assert.Equal(t, domain.NodeID("throttle"), c.NodeID)
	assert.Equal(t, copied, c.Key)
	assert.Equal(t, domain.WorkflowID("wf"), c.WorkflowID)
	assert.Equal(t, domain.ClaimPending, c.State)
	assert.Equal(t, 24*time.Hour, c.Until.Sub(c.At))
	assert.Equal(t, 1, r.claimed, "the workflow's memory holds it")

	var logs []string
	for _, run := range res.Execution.Runs {
		if run.NodeID == "throttle" {
			for _, l := range run.Logs {
				logs = append(logs, l.Text)
			}
		}
	}

	assert.Equal(t, []string{"1 item passed pending a fill: each counts once an order placed for it fills."}, logs)
}

// A test run's orders fill on its own paper account, and count in its own memory: the
// workflow's is neither read nor changed.
func TestTestRunFillsCountInItsOwnMemory(t *testing.T) {
	w := newWorld(t)
	sb := w.maker.New(testruns.Run{Workflow: copying()})

	res, err := w.executor.Execute(context.Background(), copying(), "manual", trades("0xa", "0xb"), engine.InSandbox(sb))
	require.NoError(t, err)
	require.Equal(t, domain.ExecutionSucceeded, res.Execution.Status, res.Execution.Error)

	r := w.real
	assert.Empty(t, r.orders, "no order reaches the trading service")
	assert.Zero(t, r.claimed, "nor a claim the workflow's memory")
	assert.Zero(t, r.committed, "nor a fill")

	orders := res.Execution.Test.Account.Orders
	require.Len(t, orders, 1, "the second copy of Alice waits on the first, in the run's memory")
	assert.Equal(t, domain.OrderPartial, orders[0].Status, "the 5 shares at 0.40 within its price: a part counts")
	require.Len(t, orders[0].Claims, 1)
	assert.Equal(t, domain.ClaimCounted, orders[0].Claims[0].State, "its fill counted, in the run's memory")
	assert.Equal(t, domain.NodeID("throttle"), orders[0].Claims[0].NodeID)

	limited := res.Outputs["throttle"][logic.PortLimited]
	require.Len(t, limited, 1)
	assert.Equal(t, "0xb", limited[0].JSON["txHash"])
}
