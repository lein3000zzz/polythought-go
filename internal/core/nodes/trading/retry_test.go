package trading_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/trading"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
)

// The nodes that only look things up try again what failed; the one that places orders
// never does.
func TestTradingNodesRetries(t *testing.T) {
	b := books{}

	for _, tc := range []struct {
		node     engine.Node
		retries  int
		retryAll bool
	}{
		{node: trading.NewCopySize(trading.Sources{}), retries: engine.DefaultRetries},
		{node: trading.NewRiskGuard(b, b, rules{}, markets{}, time.Now), retries: engine.DefaultRetries, retryAll: true},
		{node: trading.NewPlaceOrder(nil)},
	} {
		typ := tc.node.Type()

		t.Run(typ.Name, func(t *testing.T) {
			assert.Equal(t, tc.retries, engine.Retries(typ, domain.NodeSpec{}))
			assert.Equal(t, tc.retryAll, typ.RetryAll)
		})
	}
}

// What no wait mends fails for good, so it is not tried again; what is down for a moment
// may be.
func TestTradingNodesFailForGood(t *testing.T) {
	notATrade := engine.Item{JSON: map[string]any{"question": "Will it?"}}

	failed := func(t *testing.T, n engine.Node, params map[string]any, item engine.Item) error {
		t.Helper()

		out, err := n.Run(context.Background(), engine.RunContext{
			WorkflowID: "wf", OwnerID: "u", NodeID: "n", Params: engine.LiteralParams(n.Type(), params),
		}, engine.Ports{engine.DefaultPort: {item}})
		require.NoError(t, err)
		require.Len(t, out[engine.ErrorPort], 1)

		return out[engine.ErrorPort][0].Err
	}

	size := trading.NewCopySize(trading.Sources{
		Books: books{}, Accounts: books{}, Rules: rules{}, Markets: markets{}, Positions: theirs{}, Portfolios: theirs{},
	})
	guard := trading.NewRiskGuard(books{}, books{}, rules{}, markets{}, time.Now)

	assert.True(t, engine.IsFinal(failed(t, size, nil, notATrade)), "Copy sizing given no trade")
	assert.True(t, engine.IsFinal(failed(t, guard, nil, notATrade)), "the Risk guard given no copy")

	down := failed(t, size, map[string]any{"sizing": "proportional"}, tradeItem(domain.SideBuy, "0.5", "100", "200", nil))
	assert.False(t, engine.IsFinal(down), "the Data API down for a moment")
}

// flakyMarkets fails the first look up of one market, as Gamma may time out.
type flakyMarkets struct {
	markets

	mu     sync.Mutex
	flaky  domain.MarketID
	looked map[domain.MarketID]int
}

func (f *flakyMarkets) GetMarket(_ context.Context, id domain.MarketID) (domain.Market, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.looked[id]++; id == f.flaky && f.looked[id] == 1 {
		return domain.Market{}, errors.New("gamma: timed out")
	}

	return domain.Market{ID: id, Tags: []string{"Politics"}}, nil
}

// A copy the guard tries again counts what the copies before it took: tried alone, it
// would go over the day's cap.
func TestRiskGuardRetryKeepsTheCaps(t *testing.T) {
	m := &flakyMarkets{flaky: "0xb", looked: map[domain.MarketID]int{}}

	registry := engine.NewRegistry()
	require.NoError(t, registry.RegisterTrigger(triggers.Manual{}))
	require.NoError(t, registry.RegisterNode(trading.NewRiskGuard(books{}, books{}, rules{}, m, func() time.Time { return now })))

	executor, err := engine.NewExecutor(observability.NoopUtility(), registry, engine.WithRetryWaits(func(int) time.Duration { return 0 }))
	require.NoError(t, err)

	w := domain.Workflow{
		ID: "wf", OwnerID: "u",
		Nodes: []domain.NodeSpec{
			{ID: "manual", Type: triggers.ManualType},
			{ID: "guard", Type: trading.RiskGuardType, Params: map[string]any{"maxPerDay": "15", "categories": []any{"Politics"}}},
		},
		Connections: []domain.Connection{{From: "manual", FromPort: engine.DefaultPort, To: "guard", ToPort: engine.DefaultPort}},
	}

	other := withCopy(domain.SideBuy, map[string]any{"marketId": "0xb"})

	res, err := executor.Execute(context.Background(), w, "manual", engine.Ports{engine.DefaultPort: {withCopy(domain.SideBuy, nil), other}})
	require.NoError(t, err)
	require.Equal(t, domain.ExecutionSucceeded, res.Execution.Status, res.Execution.Error)

	out := res.Outputs["guard"][engine.DefaultPort]
	require.Len(t, out, 2)
	assert.Equal(t, "10", dollarsOf(t, out[0]).String())
	assert.Equal(t, "5", dollarsOf(t, out[1]).String(), "the $10 before it counted")
	assert.Equal(t, "the day's cap of $15.00 leaves $5.00", reason(out[1], "guard"))
	assert.Equal(t, 2, res.Execution.Runs[1].Tries)
	assert.Equal(t, map[domain.MarketID]int{"0xm": 2, "0xb": 2}, m.looked, "both weighed again")
}
