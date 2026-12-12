package markets

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	portsmocks "github.com/lein3000zzz/polythought-go/internal/mocks/ports"
	pm "github.com/lein3000zzz/polythought-go/pkg/clients/polymarket"
)

// A search Gamma gave no answer to, as when /events/keyset times out even after the
// client's own retries, is tried again: it only reads.
func TestSearchTriesAgainWhatTimedOut(t *testing.T) {
	timedOut := &pm.SendError{Method: http.MethodGet, Path: "/events/keyset", Err: context.DeadlineExceeded}
	assert.False(t, engine.IsFinal(timedOut), "no answer is worth trying again")

	events := portsmocks.NewMockEventReader(t)
	events.EXPECT().ListEvents(mock.Anything, mock.Anything).Return(ports.Page[domain.Event]{}, timedOut).Once()
	events.EXPECT().ListEvents(mock.Anything, mock.Anything).Return(ports.Page[domain.Event]{
		Items: []domain.Event{{Title: "Rain in May", Markets: []domain.Market{market("m1", "t1", "t2")}}},
	}, nil).Once()

	registry := engine.NewRegistry()
	require.NoError(t, registry.RegisterTrigger(triggers.Manual{}))
	require.NoError(t, registry.RegisterNode(NewSearch(events, nil)))

	executor, err := engine.NewExecutor(observability.NoopUtility(), registry, engine.WithRetryWaits(func(int) time.Duration { return 0 }))
	require.NoError(t, err)

	w := domain.Workflow{
		ID: "wf", OwnerID: "u",
		Nodes: []domain.NodeSpec{
			{ID: "manual", Type: triggers.ManualType},
			{ID: "search", Type: SearchType, Params: map[string]any{"query": "rain"}},
		},
		Connections: []domain.Connection{{From: "manual", FromPort: engine.DefaultPort, To: "search", ToPort: engine.DefaultPort}},
	}

	res, err := executor.Execute(context.Background(), w, "manual", inputs(1))
	require.NoError(t, err)
	require.Equal(t, domain.ExecutionSucceeded, res.Execution.Status, res.Execution.Error)
	assert.Len(t, res.Outputs["search"][engine.DefaultPort], 1)
	assert.Equal(t, 2, res.Execution.Runs[1].Tries)
}
