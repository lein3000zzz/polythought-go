//go:build db

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/logic"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
)

func TestNodeMemoryClaims(t *testing.T) {
	ctx := context.Background()

	db := fresh(t)
	mem := postgres.NewNodeMemory(db)
	alice := seedUser(t, db, "alice@example.com", domain.RoleUser)

	w := newWorkflow(alice.ID, "copy")
	require.NoError(t, postgres.NewWorkflows(db).Create(ctx, w))

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	run := domain.ExecutionID(newID())

	claim := func(node domain.NodeID, key string, at time.Time, ttl time.Duration) domain.Claim {
		return domain.Claim{
			ID: domain.ClaimID(newID()), WorkflowID: w.ID, NodeID: node, Key: key, At: at, Until: at.Add(ttl),
			State: domain.ClaimPending,
		}
	}

	t.Run("pending entries count toward a Throttle's limit, whenever they passed", func(t *testing.T) {
		a, b := claim("throttle", "alice", now, time.Hour), claim("throttle", "alice", now, time.Hour)

		got, err := mem.AdmitClaims(ctx, run, []domain.Claim{a, b}, 1, now.Add(-time.Hour), now)
		require.NoError(t, err)
		assert.Equal(t, []domain.ClaimID{a.ID}, got)

		later := now.Add(3 * time.Hour) // past its window and its expiry
		c := claim("throttle", "alice", later, time.Hour)

		got, err = mem.AdmitClaims(ctx, run, []domain.Claim{c}, 1, later.Add(-time.Hour), later)
		require.NoError(t, err)
		assert.Empty(t, got, "pending: it counts while its order may still fill")

		members, err := mem.Admit(ctx, w.ID, "throttle", "alice", []string{"m"}, 1, later.Add(-time.Hour), later, later.Add(time.Hour))
		require.NoError(t, err)
		assert.Empty(t, members, "counting as items pass sees it too")

		n, err := mem.Sweep(ctx, later)
		require.NoError(t, err)
		assert.Zero(t, n, "a sweep leaves it")

		n, err = mem.Count(ctx, w.ID, "throttle", later)
		require.NoError(t, err)
		assert.Equal(t, 1, n, "it shows among what the node remembers")

		// Its order filled: counted from then, for as long as it was to be.
		fill := later.Add(time.Minute)
		require.NoError(t, mem.Commit(ctx, []domain.ClaimID{a.ID}, fill))
		require.NoError(t, mem.Commit(ctx, []domain.ClaimID{a.ID}, fill.Add(time.Hour)), "a second commit changes nothing")

		got, err = mem.AdmitClaims(ctx, run, []domain.Claim{c}, 1, fill.Add(59*time.Minute-time.Hour), fill.Add(59*time.Minute))
		require.NoError(t, err)
		assert.Empty(t, got, "an hour from its fill")

		end := fill.Add(time.Hour + time.Second)
		got, err = mem.AdmitClaims(ctx, run, []domain.Claim{c}, 1, end.Add(-time.Hour), end)
		require.NoError(t, err)
		assert.Equal(t, []domain.ClaimID{c.ID}, got, "an hour past its fill, room again")
	})

	t.Run("a pending key is seen by Only new", func(t *testing.T) {
		a := claim("new", "tx1", now, time.Hour)

		got, err := mem.RememberClaims(ctx, run, []domain.Claim{a, claim("new", "tx1", now, time.Hour)})
		require.NoError(t, err)
		assert.Equal(t, []domain.ClaimID{a.ID}, got, "a key given twice once")

		later := now.Add(2 * time.Hour)

		got, err = mem.RememberClaims(ctx, run, []domain.Claim{claim("new", "tx1", later, time.Hour)})
		require.NoError(t, err)
		assert.Empty(t, got, "pending past its expiry: still seen")

		fresh, err := mem.Remember(ctx, w.ID, "new", []string{"tx1"}, later, later.Add(time.Hour))
		require.NoError(t, err)
		assert.Empty(t, fresh, "by counting as items pass too")
	})

	t.Run("the run holds its entries until it ends; then a release forgets them", func(t *testing.T) {
		mine := domain.ExecutionID(newID())
		a := claim("held", "k", now, time.Hour)

		_, err := mem.AdmitClaims(ctx, mine, []domain.Claim{a}, 5, now.Add(-time.Hour), now)
		require.NoError(t, err)

		require.NoError(t, mem.Release(ctx, []domain.ClaimID{a.ID}))

		n, err := mem.Count(ctx, w.ID, "held", now)
		require.NoError(t, err)
		assert.Equal(t, 1, n, "its run still holds it")

		ids, err := mem.EndRun(ctx, mine)
		require.NoError(t, err)
		assert.Equal(t, []domain.ClaimID{a.ID}, ids)

		require.NoError(t, mem.Release(ctx, ids))

		n, err = mem.Count(ctx, w.ID, "held", now)
		require.NoError(t, err)
		assert.Zero(t, n)
	})

	t.Run("a counted entry is never released", func(t *testing.T) {
		a := claim("kept", "k", now, time.Hour)

		_, err := mem.AdmitClaims(ctx, "", []domain.Claim{a}, 5, now.Add(-time.Hour), now)
		require.NoError(t, err)
		require.NoError(t, mem.Commit(ctx, []domain.ClaimID{a.ID}, now))
		require.NoError(t, mem.Release(ctx, []domain.ClaimID{a.ID}))

		n, err := mem.Count(ctx, w.ID, "kept", now)
		require.NoError(t, err)
		assert.Equal(t, 1, n)
	})

	t.Run("orphans: the entries of runs that ended unheard, a waiting run's kept", func(t *testing.T) {
		db := fresh(t)
		mem := postgres.NewNodeMemory(db)
		bob := seedUser(t, db, "bob@example.com", domain.RoleUser)
		waiting := seedWaiting(t, db, bob, now.Add(time.Hour))

		lost := domain.Claim{
			ID: domain.ClaimID(newID()), WorkflowID: waiting.WorkflowID, NodeID: "throttle", Key: "a", At: now,
			Until: now.Add(time.Hour), State: domain.ClaimPending,
		}
		waits := lost
		waits.ID, waits.Key = domain.ClaimID(newID()), "b"

		_, err := mem.AdmitClaims(ctx, domain.ExecutionID(newID()), []domain.Claim{lost}, 5, now.Add(-time.Hour), now)
		require.NoError(t, err)
		_, err = mem.AdmitClaims(ctx, waiting.ExecutionID, []domain.Claim{waits}, 5, now.Add(-time.Hour), now)
		require.NoError(t, err)

		ids, err := mem.Orphans(ctx)
		require.NoError(t, err)
		assert.Equal(t, []domain.ClaimID{lost.ID}, ids)

		require.NoError(t, mem.Release(ctx, ids))
		require.NoError(t, mem.Release(ctx, []domain.ClaimID{waits.ID}))

		n, err := mem.Count(ctx, waiting.WorkflowID, "throttle", now)
		require.NoError(t, err)
		assert.Equal(t, 1, n, "the waiting run's stays its own")
	})
}

func TestLedgerClaims(t *testing.T) {
	ctx := context.Background()

	db := fresh(t)
	ledger := postgres.NewLedger(db)
	alice := seedUser(t, db, "alice@example.com", domain.RoleUser)

	w := newWorkflow(alice.ID, "copy")
	require.NoError(t, postgres.NewWorkflows(db).Create(ctx, w))

	claims := []domain.Claim{{
		ID: "c1", WorkflowID: w.ID, NodeID: "throttle", Key: "0xabc", At: at, Until: at.Add(24 * time.Hour),
		State: domain.ClaimPending,
	}}

	o := domain.PlacedOrder{
		OrderRequest: domain.OrderRequest{
			WorkflowID: w.ID, OwnerID: alice.ID, NodeID: "buy", Mode: domain.ModePaper, TokenID: "t-yes", MarketID: "0xm",
			Side: domain.SideBuy, Type: domain.OrderGTC, Price: num("0.40"), Shares: num("10"), Claims: claims,
		},
		ID: domain.OrderID(newID()), Status: domain.OrderOpen, CreatedAt: at,
	}
	require.NoError(t, ledger.Record(ctx, o, nil))

	plain := o
	plain.ID, plain.Claims = domain.OrderID(newID()), nil
	require.NoError(t, ledger.Record(ctx, plain, nil))

	got, err := ledger.Order(ctx, o.ID)
	require.NoError(t, err)
	assert.Equal(t, claims, got.Claims, "kept as placed")

	claiming, err := ledger.Claiming(ctx, w.ID)
	require.NoError(t, err)
	require.Len(t, claiming, 1)
	assert.Equal(t, o.ID, claiming[0].ID)

	all, err := ledger.Claiming(ctx, "")
	require.NoError(t, err)
	assert.Len(t, all, 1)

	// An update leaves them; setting them replaces them.
	got.Status, got.Claims = domain.OrderCanceled, nil
	require.NoError(t, ledger.Update(ctx, got, nil))

	got, err = ledger.Order(ctx, o.ID)
	require.NoError(t, err)
	assert.Equal(t, claims, got.Claims)

	released := []domain.Claim{claims[0]}
	released[0].State = domain.ClaimReleased
	require.NoError(t, ledger.SetClaims(ctx, o.ID, released))

	got, err = ledger.Order(ctx, o.ID)
	require.NoError(t, err)
	assert.Equal(t, released, got.Claims)

	claiming, err = ledger.Claiming(ctx, w.ID)
	require.NoError(t, err)
	assert.Empty(t, claiming, "none pending")

	require.ErrorIs(t, ledger.SetClaims(ctx, domain.OrderID(newID()), released), domain.ErrNotFound)
}

// One trader's book: asks at 0.50, deep.
type claimBooks struct{}

func (claimBooks) OrderBooks(_ context.Context, tokens ...domain.TokenID) ([]domain.OrderBook, error) {
	return []domain.OrderBook{{
		MarketID: "0xm", TokenID: tokens[0],
		Asks: []domain.Level{{Price: num("0.50"), Size: num("1000")}},
		Bids: []domain.Level{{Price: num("0.30"), Size: num("1000")}},
	}}, nil
}

func (claimBooks) TradingRules(context.Context, domain.MarketID) (domain.TradingRules, error) {
	return domain.TradingRules{MarketID: "0xm", TickSize: num("0.01"), MinOrderSize: num("1")}, nil
}

func (claimBooks) ListMarkets(context.Context, ports.MarketFilter) (ports.Page[domain.Market], error) {
	return ports.Page[domain.Market]{Items: []domain.Market{{ID: "0xm"}}}, nil
}

func (claimBooks) GetMarket(context.Context, domain.MarketID) (domain.Market, error) {
	return domain.Market{ID: "0xm", Status: domain.MarketOpen}, nil
}

func (claimBooks) GetMarketBySlug(context.Context, string) (domain.Market, error) {
	return domain.Market{}, domain.ErrNotFound
}

// A Throttle of one copy a day that counts fills, its orders through the trading service,
// over Postgres: a resting order holds the place, across a restart, until it ends.
func TestThrottleCountsFillsOverPostgres(t *testing.T) {
	ctx := context.Background()

	db := fresh(t)
	alice := seedUser(t, db, "alice@example.com", domain.RoleUser)
	ledger, mem := postgres.NewLedger(db), postgres.NewNodeMemory(db)

	w := newWorkflow(alice.ID, "copy")
	require.NoError(t, postgres.NewWorkflows(db).Create(ctx, w))

	now := at
	service := func() *trading.Service {
		return trading.New(trading.Deps{
			Ledger: ledger, Books: claimBooks{}, Rules: claimBooks{}, Markets: claimBooks{},
			Logger:       observability.NoopUtility().Logger,
			PaperBalance: func() decimal.Decimal { return num("1000") },
			Now:          func() time.Time { return now },
			Claims:       mem,
		})
	}

	svc := service()
	throttle := logic.NewThrottle(mem).WithClock(func() time.Time { return now })

	// pass runs the Throttle on a copy of trader as run, and places what passes at price,
	// a GTC: the order, if it passed.
	pass := func(run domain.ExecutionID, trader, price string) *domain.PlacedOrder {
		t.Helper()

		out, err := throttle.Run(ctx, engine.RunContext{
			ExecutionID: run, WorkflowID: w.ID, OwnerID: alice.ID, NodeID: "throttle",
			Params: engine.LiteralParams(throttle.Type(), map[string]any{
				"limit": 1, "per": "24h", "field": "trader", "count": logic.CountFilled,
			}),
		}, engine.Ports{engine.DefaultPort: {{JSON: map[string]any{"trader": trader}}}})
		require.NoError(t, err)

		passed := out[engine.DefaultPort]
		if len(passed) == 0 {
			return nil
		}

		if price == "" { // the copy went no further
			return &domain.PlacedOrder{}
		}

		o, err := svc.Place(ctx, domain.OrderRequest{
			WorkflowID: w.ID, OwnerID: alice.ID, NodeID: "buy", TokenID: "t-yes", Side: domain.SideBuy,
			Type: domain.OrderGTC, Price: num(price), Shares: num("10"), Claims: passed[0].Claims,
		})
		require.NoError(t, err)

		return &o
	}

	r1 := domain.ExecutionID(newID())
	resting := pass(r1, "alice", "0.40")
	require.NotNil(t, resting)
	require.Equal(t, domain.OrderOpen, resting.Status)
	svc.RunEnded(ctx, w.ID, r1)

	now = now.Add(time.Hour)
	assert.Nil(t, pass(domain.ExecutionID(newID()), "alice", "0.40"), "her first copy rests: it counts, pending")

	// A run the server's stop cut short, Bob's copy placing nothing.
	require.NotNil(t, pass(domain.ExecutionID(newID()), "bob", ""))

	// The server starts again.
	svc = service()
	require.NoError(t, svc.RecoverClaims(ctx))

	assert.Nil(t, pass(domain.ExecutionID(newID()), "alice", "0.40"), "her resting copy still holds its place")

	r2 := domain.ExecutionID(newID())
	bob := pass(r2, "bob", "0.40")
	require.NotNil(t, bob, "Bob's copy that placed nothing counted nothing")
	svc.RunEnded(ctx, w.ID, r2)

	// Her resting copy is cancelled, unfilled: her place is free.
	_, err := svc.CancelOrders(ctx, ports.CancelRequest{WorkflowID: w.ID, OrderID: resting.ID})
	require.NoError(t, err)

	got, err := ledger.Order(ctx, resting.ID)
	require.NoError(t, err)
	require.Len(t, got.Claims, 1)
	assert.Equal(t, domain.ClaimReleased, got.Claims[0].State)

	r3 := domain.ExecutionID(newID())
	filled := pass(r3, "alice", "0.50")
	require.NotNil(t, filled, "a copy that never happened left her place free")
	require.Equal(t, domain.OrderFilled, filled.Status, filled.Reason)
	svc.RunEnded(ctx, w.ID, r3)

	got, err = ledger.Order(ctx, filled.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.ClaimCounted, got.Claims[0].State)

	now = now.Add(23 * time.Hour)
	assert.Nil(t, pass(domain.ExecutionID(newID()), "alice", "0.50"), "her filled copy counts for a day")

	now = now.Add(2 * time.Hour)
	assert.NotNil(t, pass(domain.ExecutionID(newID()), "alice", ""), "a day after it filled, room again")
}
