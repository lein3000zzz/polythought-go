//go:build db

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

func TestMarketCaps(t *testing.T) {
	ctx := context.Background()

	db := fresh(t)
	users := postgres.NewUsers(db)
	u := seedUser(t, db, "caps@example.com", domain.RoleUser)
	assert.Equal(t, domain.MarketCaps{}, u.MarketCaps, "none to start with")

	forty := num("40.00")
	require.NoError(t, users.SetMarketCaps(ctx, u.ID, domain.MarketCaps{Live: &forty}))

	got, err := users.ByID(ctx, u.ID)
	require.NoError(t, err)
	require.NotNil(t, got.MarketCaps.Live)
	assert.Equal(t, "40", got.MarketCaps.Live.String())
	assert.Nil(t, got.MarketCaps.Paper)

	require.NoError(t, users.Update(ctx, got), "an admin's update leaves it")

	got, err = users.ByID(ctx, u.ID)
	require.NoError(t, err)
	assert.NotNil(t, got.MarketCaps.Live)

	require.NoError(t, users.SetMarketCaps(ctx, u.ID, domain.MarketCaps{}))

	got, err = users.ByID(ctx, u.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.MarketCaps{}, got.MarketCaps, "no cap again")

	zero := decimal.Zero
	require.Error(t, users.SetMarketCaps(ctx, u.ID, domain.MarketCaps{Paper: &zero}), "the table keeps a cap above $0")
}

func TestOwnerExposure(t *testing.T) {
	ctx := context.Background()

	db := fresh(t)
	ledger := postgres.NewLedger(db)
	workflows := postgres.NewWorkflows(db)
	alice := seedUser(t, db, "alice@example.com", domain.RoleUser)
	bob := seedUser(t, db, "bob@example.com", domain.RoleUser)
	wallet := seedWallet(t, db, alice, "0x7777777777777777777777777777777777777777")
	theirs := seedWallet(t, db, bob, "0x8888888888888888888888888888888888888888")

	v1, long, gone, bobs := newWorkflow(alice.ID, "near v1"), newWorkflow(alice.ID, "near long"), newWorkflow(alice.ID, "gone"),
		newWorkflow(bob.ID, "bob's")
	for _, w := range []domain.Workflow{v1, long, gone, bobs} {
		require.NoError(t, workflows.Create(ctx, w))
	}

	_, err := ledger.OpenPaperAccount(ctx, domain.PaperAccount{WorkflowID: v1.ID, OwnerID: alice.ID, Cash: num("100"), StartedWith: num("100"), StartedAt: at})
	require.NoError(t, err)

	n := 0
	order := func(w domain.Workflow, mode domain.TradingMode, side domain.Side, status domain.OrderStatus, market domain.MarketID, token domain.TokenID) domain.PlacedOrder {
		n++

		o := domain.PlacedOrder{
			OrderRequest: domain.OrderRequest{
				WorkflowID: w.ID, OwnerID: w.OwnerID, NodeID: "buy", Mode: mode, TokenID: token, MarketID: market,
				Side: side, Type: domain.OrderGTC, Price: num("0.5"), Shares: num("10"),
			},
			ID: domain.OrderID(newID()), Status: status, CreatedAt: at.Add(time.Duration(n) * time.Second),
		}

		if mode == domain.ModeLive {
			o.WalletID, o.ClobID = wallet.ID, "0x"+newID()
			if w.OwnerID == bob.ID {
				o.WalletID = theirs.ID
			}
		}

		return o
	}

	held := func(w domain.Workflow, mode domain.TradingMode, market domain.MarketID, token domain.TokenID, shares, cost string) {
		o := order(w, mode, domain.SideBuy, domain.OrderFilled, market, token)
		if num(shares).IsPositive() {
			o.Fills = []domain.OrderFill{{Price: num("0.5"), Shares: num(shares), Dollars: num(cost), Fee: decimal.Zero}}
		}

		change := &ports.LedgerChange{Holding: domain.Holding{
			WorkflowID: w.ID, Mode: mode, TokenID: token, MarketID: market, Shares: num(shares), Cost: num(cost),
			Realized: decimal.Zero, UpdatedAt: o.CreatedAt,
		}}
		if mode == domain.ModePaper {
			change.Cash = num(cost).Neg()
		}

		require.NoError(t, ledger.Record(ctx, o, change))
	}

	held(v1, domain.ModePaper, "0xm", "t-yes", "10", "5")
	held(gone, domain.ModeLive, "0xm", "t-no", "4", "2")
	held(long, domain.ModeLive, "0xm", "t-yes", "0", "0") // sold out of
	held(long, domain.ModeLive, "0xother", "t-other", "8", "4")
	held(bobs, domain.ModeLive, "0xm", "t-yes", "6", "3")

	open := order(long, domain.ModeLive, domain.SideBuy, domain.OrderOpen, "0xm", "t-yes")
	pending := order(v1, domain.ModeLive, domain.SideBuy, domain.OrderPending, "0xm", "t-no")

	for _, o := range []domain.PlacedOrder{
		open, pending,
		order(long, domain.ModeLive, domain.SideSell, domain.OrderOpen, "0xm", "t-yes"),      // a sell
		order(long, domain.ModeLive, domain.SideBuy, domain.OrderCanceled, "0xm", "t-yes"),   // done
		order(long, domain.ModePaper, domain.SideBuy, domain.OrderOpen, "0xm", "t-yes"),      // paper
		order(bobs, domain.ModeLive, domain.SideBuy, domain.OrderOpen, "0xm", "t-yes"),       // bob's
		order(long, domain.ModeLive, domain.SideBuy, domain.OrderOpen, "0xother", "t-other"), // another market
	} {
		require.NoError(t, ledger.Record(ctx, o, nil))
	}

	require.NoError(t, workflows.Delete(ctx, alice.ID, gone.ID))

	e, err := ledger.OwnerExposure(ctx, alice.ID, domain.ModeLive, "0xm")
	require.NoError(t, err)

	require.Len(t, e.Holdings, 1, "with shares, alice's, live, in the market")
	assert.Equal(t, domain.TokenID("t-no"), e.Holdings[0].TokenID)
	assert.Equal(t, "2", e.Holdings[0].Cost.String())
	assert.Equal(t, "gone", e.Holdings[0].Workflow, "a deleted workflow's live holding, by its name")
	assert.True(t, e.Holdings[0].Deleted)

	require.Len(t, e.Buys, 2, "buys resting or pending, alice's, live, in the market")
	assert.Equal(t, open.ID, e.Buys[0].ID)
	assert.Equal(t, "near long", e.Buys[0].Workflow)
	assert.False(t, e.Buys[0].Deleted)
	assert.Equal(t, pending.ID, e.Buys[1].ID)

	all, err := ledger.OwnerExposure(ctx, alice.ID, domain.ModeLive, "")
	require.NoError(t, err)
	assert.Len(t, all.Holdings, 2, "every market")
	assert.Len(t, all.Buys, 3)

	paper, err := ledger.OwnerExposure(ctx, alice.ID, domain.ModePaper, "0xm")
	require.NoError(t, err)
	require.Len(t, paper.Holdings, 1)
	assert.Equal(t, "near v1", paper.Holdings[0].Workflow)
	require.Len(t, paper.Buys, 1)
}
