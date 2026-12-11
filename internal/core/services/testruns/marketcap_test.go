package testruns

import (
	"context"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
)

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

// capped is a user with a $100 cap on one market on paper.
type capped struct{}

func (capped) ByID(_ context.Context, id domain.UserID) (domain.User, error) {
	limit := dec("100")
	return domain.User{ID: id, MarketCaps: domain.MarketCaps{Paper: &limit}}, nil
}

func (capped) SetLiveStopped(context.Context, domain.UserID, time.Time) error { return nil }

// book has asks deep enough for any buy at 0.50.
type book struct{}

func (book) OrderBooks(_ context.Context, tokens ...domain.TokenID) ([]domain.OrderBook, error) {
	return []domain.OrderBook{{MarketID: "m1", TokenID: tokens[0], Asks: []domain.Level{{Price: dec("0.50"), Size: dec("100000")}}}}, nil
}

func (book) TradingRules(context.Context, domain.MarketID) (domain.TradingRules, error) {
	return domain.TradingRules{MarketID: "m1", TickSize: dec("0.01"), MinOrderSize: dec("1")}, nil
}

func (book) ListMarkets(context.Context, ports.MarketFilter) (ports.Page[domain.Market], error) {
	return ports.Page[domain.Market]{Items: []domain.Market{{ID: "m1"}}}, nil
}

func (book) GetMarket(context.Context, domain.MarketID) (domain.Market, error) {
	return domain.Market{ID: "m1"}, nil
}

func (book) GetMarketBySlug(context.Context, string) (domain.Market, error) {
	return domain.Market{ID: "m1"}, nil
}

// The owner's cap on one market across their workflows neither counts a test run's
// throwaway account nor is used up by it: the account is in no real books, and its buys
// are not checked against the cap.
func TestMarketCapLeavesTestRunsOut(t *testing.T) {
	ctx := context.Background()
	books := newLedger() // the real books, in memory here

	real := trading.New(trading.Deps{
		Ledger: books, Books: book{}, Rules: book{}, Markets: book{}, Logger: logging.Noop(),
		PaperBalance: func() decimal.Decimal { return dec("1000") }, Users: capped{},
	})
	wrapped := Trading{Real: real, Books: books}
	exposures := Exposures{Real: real}

	buy := func(ctx context.Context, w domain.WorkflowID, dollars string) domain.PlacedOrder {
		t.Helper()

		o, err := wrapped.Place(ctx, domain.OrderRequest{
			WorkflowID: w, OwnerID: "u1", TokenID: "t1", MarketID: "m1", Side: domain.SideBuy, Type: domain.OrderFAK,
			Price: dec("0.50"), Dollars: dec(dollars),
		})
		require.NoError(t, err)

		return o
	}

	assert.Equal(t, domain.OrderFilled, buy(ctx, "wf-a", "60").Status, "a real buy within the cap")

	maker := NewMaker(Reads{Books: book{}, Rules: book{}, Markets: book{}, PaperBalance: func() decimal.Decimal { return dec("1000") }, Logger: logging.Noop()})
	sb := maker.New(Run{Workflow: domain.Workflow{ID: "wf-b", OwnerID: "u1"}})
	inTest := ports.WithSandbox(ctx, sb)

	// $90 more would pass the cap for real; the test run's account is its own.
	o := buy(inTest, "wf-b", "90")
	assert.Equal(t, domain.OrderFilled, o.Status, o.Reason)

	room, err := exposures.MarketRoom(inTest, "u1", domain.ModePaper, "m1")
	require.NoError(t, err)
	assert.False(t, room.HasCap, "a test run knows no cap")
	assert.True(t, dec("90").Equal(room.Used), "and its code sees its own account alone: %s", room.Used)

	held, err := exposures.HoldingsAcross(inTest, "u1", domain.ModePaper, "")
	require.NoError(t, err)
	require.Len(t, held, 1)
	require.Len(t, held[0].Workflows, 1)
	assert.Equal(t, domain.WorkflowID("wf-b"), held[0].Workflows[0].WorkflowID, "not the workflows' real holdings")

	// For real, the cap sees the $60 alone: $30 fits, $20 more does not.
	room, err = exposures.MarketRoom(ctx, "u1", domain.ModePaper, "m1")
	require.NoError(t, err)
	assert.True(t, dec("60").Equal(room.Used), "the test run's $90 is not counted: %s", room.Used)

	assert.Equal(t, domain.OrderFilled, buy(ctx, "wf-a", "30").Status)

	refused := buy(ctx, "wf-a", "20")
	assert.Equal(t, domain.OrderRefused, refused.Status)
	assert.Contains(t, refused.Reason, "$90.00 in it already")

	assert.Len(t, books.ordersWhere(func(domain.PlacedOrder) bool { return true }), 3, "the test run's order is in no real books")
}
