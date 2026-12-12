package trading_test

import (
	"context"
	"maps"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
)

// entry is a claim's place in node memory.
type entry struct {
	pending   bool
	run       domain.ExecutionID
	at, until time.Time
}

// claimMemory is node memory as the trading service sees it: each claim's entry.
type claimMemory struct {
	mu      sync.Mutex
	entries map[domain.ClaimID]entry
	commits int
}

var _ ports.ClaimMemory = (*claimMemory)(nil)

func newClaimMemory() *claimMemory {
	return &claimMemory{entries: map[domain.ClaimID]entry{}}
}

// hold is a Throttle letting an item in: its entry pending, held by its run.
func (m *claimMemory) hold(c domain.Claim, run domain.ExecutionID) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.entries[c.ID] = entry{pending: true, run: run, at: c.At, until: c.Until}
}

func (m *claimMemory) get(id domain.ClaimID) (entry, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	e, ok := m.entries[id]

	return e, ok
}

func (m *claimMemory) committed() int {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.commits
}

func (m *claimMemory) Commit(_ context.Context, ids []domain.ClaimID, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, id := range ids {
		if e, ok := m.entries[id]; ok && e.pending {
			m.entries[id] = entry{at: at, until: at.Add(e.until.Sub(e.at))}
			m.commits++
		}
	}

	return nil
}

func (m *claimMemory) Release(_ context.Context, ids []domain.ClaimID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, id := range ids {
		if e, ok := m.entries[id]; ok && e.pending && e.run == "" {
			delete(m.entries, id)
		}
	}

	return nil
}

func (m *claimMemory) EndRun(_ context.Context, run domain.ExecutionID) ([]domain.ClaimID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out []domain.ClaimID

	for id, e := range m.entries {
		if e.run == run {
			e.run = ""
			m.entries[id] = e
			out = append(out, id)
		}
	}

	return out, nil
}

// Orphans: no run waits here.
func (m *claimMemory) Orphans(context.Context) ([]domain.ClaimID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out []domain.ClaimID

	for id, e := range m.entries {
		if e.pending {
			e.run = ""
			m.entries[id] = e
			out = append(out, id)
		}
	}

	return out, nil
}

// movingClock is a time the test moves while the service reads it.
type movingClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *movingClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.at
}

func (c *movingClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.at = c.at.Add(d)
}

// claim is the place a Throttle gave Alice's trade, for a day.
func claim(id domain.ClaimID) domain.Claim {
	return domain.Claim{
		ID: id, WorkflowID: "wf", NodeID: "throttle", Key: string(alice), At: at, Until: at.Add(24 * time.Hour),
		State: domain.ClaimPending,
	}
}

// claiming is req placed for an item of run-1 that holds claim id.
func claiming(req domain.OrderRequest, id domain.ClaimID) domain.OrderRequest {
	req.ExecutionID, req.Claims = "run-1", []domain.Claim{claim(id)}
	return req
}

type claimWorld struct {
	l     *ledger
	f     *feed
	mem   *claimMemory
	clock *movingClock
	svc   *trading.Service
}

// claimService is a paper trading service counting claims in mem; resting, it fills
// resting orders as the feed trades.
func claimService(t *testing.T, l *ledger, mem *claimMemory, c *movingClock, f *feed, resting bool) *trading.Service {
	t.Helper()

	now := at
	svc := paperService(l, f, &now, func(deps *trading.Deps) {
		deps.Claims, deps.Now = mem, c.Now
		deps.Books = books{book: domain.OrderBook{
			Asks: []domain.Level{{Price: d("0.50"), Size: d("4")}, {Price: d("0.51"), Size: d("100")}},
			Bids: []domain.Level{{Price: d("0.48"), Size: d("100")}},
		}}
	})

	if resting {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})

		go func() {
			defer close(done)
			svc.RestEvery(ctx, time.Millisecond)
		}()

		t.Cleanup(func() {
			cancel()
			<-done
		})
	}

	return svc
}

func newClaimWorld(t *testing.T, resting bool) claimWorld {
	t.Helper()

	w := claimWorld{l: newLedger(), f: &feed{}, mem: newClaimMemory(), clock: &movingClock{at: at}}
	w.svc = claimService(t, w.l, w.mem, w.clock, w.f, resting)

	return w
}

// place places req for an item holding claim id, which the Throttle let in.
func (w claimWorld) place(t *testing.T, req domain.OrderRequest, id domain.ClaimID) domain.PlacedOrder {
	t.Helper()

	w.mem.hold(claim(id), "run-1")

	o, err := w.svc.Place(context.Background(), claiming(req, id))
	require.NoError(t, err)

	return o
}

// claimsOf are the states of an order's claims, as the ledger keeps them.
func (w claimWorld) claimsOf(t *testing.T, id domain.OrderID) []domain.ClaimState {
	t.Helper()

	o, err := w.l.Order(context.Background(), id)
	require.NoError(t, err)

	var out []domain.ClaimState
	for _, c := range o.Claims {
		out = append(out, c.State)
	}

	return out
}

func TestClaimsCountAsOrdersFill(t *testing.T) {
	ctx := context.Background()

	t.Run("a fill at once counts it, as of then", func(t *testing.T) {
		w := newClaimWorld(t, false)

		req := order(domain.SideBuy, alice, "10")
		req.Price = d("0.51")

		o := w.place(t, req, "c1")
		require.Equal(t, domain.OrderFilled, o.Status, o.Reason)

		e, ok := w.mem.get("c1")
		require.True(t, ok)
		assert.Equal(t, entry{at: at, until: at.Add(24 * time.Hour)}, e, "counted for good, no run holding it")
		assert.Equal(t, []domain.ClaimState{domain.ClaimCounted}, w.claimsOf(t, o.ID))

		w.svc.RunEnded(ctx, "wf", "run-1")
		_, ok = w.mem.get("c1")
		assert.True(t, ok, "the run's end leaves a counted claim")
		assert.Equal(t, 1, w.mem.committed())
	})

	t.Run("a part counts it", func(t *testing.T) {
		w := newClaimWorld(t, false)

		req := order(domain.SideBuy, alice, "10")
		req.Price = d("0.50")

		o := w.place(t, req, "c1")
		require.Equal(t, domain.OrderPartial, o.Status, "the book had 4")

		e, _ := w.mem.get("c1")
		assert.False(t, e.pending)
		assert.Equal(t, []domain.ClaimState{domain.ClaimCounted}, w.claimsOf(t, o.ID))
	})

	t.Run("refused, it is released once its run ends", func(t *testing.T) {
		w := newClaimWorld(t, false)

		req := order(domain.SideBuy, alice, "1000")
		req.Price = d("0.50")

		o := w.place(t, req, "c1")
		require.Equal(t, domain.OrderRefused, o.Status)
		assert.Equal(t, []domain.ClaimState{domain.ClaimReleased}, w.claimsOf(t, o.ID))

		e, ok := w.mem.get("c1")
		require.True(t, ok, "its run still holds it: it may place another")
		assert.True(t, e.pending)

		w.svc.RunEnded(ctx, "wf", "run-1")
		_, ok = w.mem.get("c1")
		assert.False(t, ok, "nothing filled: the place is free again")
		assert.Zero(t, w.mem.committed())
	})

	t.Run("unfilled, it is released once its run ends", func(t *testing.T) {
		w := newClaimWorld(t, false)

		req := order(domain.SideBuy, alice, "10")
		req.Type, req.Price = domain.OrderFOK, d("0.50")

		o := w.place(t, req, "c1")
		require.Equal(t, domain.OrderUnfilled, o.Status)

		w.svc.RunEnded(ctx, "wf", "run-1")
		_, ok := w.mem.get("c1")
		assert.False(t, ok)
	})

	t.Run("an order of an item that claims nothing counts nothing", func(t *testing.T) {
		w := newClaimWorld(t, false)

		req := order(domain.SideBuy, alice, "10")
		req.Price = d("0.51")

		o, err := w.svc.Place(ctx, req)
		require.NoError(t, err)
		require.Equal(t, domain.OrderFilled, o.Status)

		got, err := w.l.Order(ctx, o.ID)
		require.NoError(t, err)
		assert.Empty(t, got.Claims)
		assert.Zero(t, w.mem.committed())
	})

	t.Run("without a memory to count in, an order keeps no claims", func(t *testing.T) {
		now := at
		l := newLedger()
		svc := paperService(l, &feed{}, &now)

		req := order(domain.SideBuy, alice, "4")
		req.Price = d("0.50")

		o, err := svc.Place(ctx, claiming(req, "c1"))
		require.NoError(t, err)

		got, err := l.Order(ctx, o.ID)
		require.NoError(t, err)
		assert.Empty(t, got.Claims)
	})
}

func TestClaimsWhileOrdersRest(t *testing.T) {
	ctx := context.Background()

	t.Run("a resting order that fills hours later counts it, as of its fill", func(t *testing.T) {
		w := newClaimWorld(t, true)

		o := w.place(t, rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"), "c1")
		require.Equal(t, domain.OrderOpen, o.Status)

		w.svc.RunEnded(ctx, "wf", "run-1")

		e, ok := w.mem.get("c1")
		require.True(t, ok, "its order holds it once its run ended")
		assert.True(t, e.pending, "pending: it counts toward the limit meanwhile")
		assert.Equal(t, []domain.ClaimState{domain.ClaimPending}, w.claimsOf(t, o.ID))

		w.clock.add(5 * time.Hour)
		w.f.trade(t, "0.39", "4")

		require.Eventually(t, func() bool {
			e, _ := w.mem.get("c1")
			return !e.pending
		}, time.Second, time.Millisecond)

		e, _ = w.mem.get("c1")
		fill := at.Add(5 * time.Hour)
		assert.Equal(t, entry{at: fill, until: fill.Add(24 * time.Hour)}, e, "a day from its fill")
		assert.Equal(t, []domain.ClaimState{domain.ClaimCounted}, w.claimsOf(t, o.ID))

		// More fills, then a cancel: it stays counted, once.
		w.f.trade(t, "0.39", "2")
		require.Eventually(t, func() bool {
			got, _ := w.l.Order(ctx, o.ID)
			return len(got.Fills) == 2
		}, time.Second, time.Millisecond)

		_, err := w.svc.CancelOrders(ctx, ports.CancelRequest{WorkflowID: "wf", OrderID: o.ID})
		require.NoError(t, err)

		assert.Equal(t, 1, w.mem.committed(), "a claim counts once, however many fills")
		_, ok = w.mem.get("c1")
		assert.True(t, ok, "its cancel leaves what filled counted")
	})

	t.Run("filled in part as it is placed, it counts at once", func(t *testing.T) {
		w := newClaimWorld(t, false)

		o := w.place(t, rest(domain.OrderGTC, domain.SideBuy, "0.50", "10"), "c1")
		require.Equal(t, domain.OrderOpen, o.Status)
		require.Len(t, o.Fills, 1, "the 4 the book had")

		e, _ := w.mem.get("c1")
		assert.False(t, e.pending)
		assert.Equal(t, []domain.ClaimState{domain.ClaimCounted}, w.claimsOf(t, o.ID))
	})

	t.Run("cancelled with nothing filled, it is released", func(t *testing.T) {
		w := newClaimWorld(t, false)

		o := w.place(t, rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"), "c1")
		w.svc.RunEnded(ctx, "wf", "run-1")

		_, err := w.svc.CancelOrders(ctx, ports.CancelRequest{WorkflowID: "wf", OrderID: o.ID})
		require.NoError(t, err)

		_, ok := w.mem.get("c1")
		assert.False(t, ok)
		assert.Equal(t, []domain.ClaimState{domain.ClaimReleased}, w.claimsOf(t, o.ID))
	})

	t.Run("expired with nothing filled, it is released", func(t *testing.T) {
		w := newClaimWorld(t, true)

		req := rest(domain.OrderGTD, domain.SideBuy, "0.40", "10")
		req.Expires = at.Add(time.Hour)

		o := w.place(t, req, "c1")
		w.svc.RunEnded(ctx, "wf", "run-1")

		w.clock.add(time.Hour)

		require.Eventually(t, func() bool {
			_, ok := w.mem.get("c1")
			return !ok
		}, time.Second, time.Millisecond)

		got, err := w.l.Order(ctx, o.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.OrderExpired, got.Status)
		assert.Equal(t, []domain.ClaimState{domain.ClaimReleased}, w.claimsOf(t, o.ID))
	})

	t.Run("two orders of one item: one resting holds it while the other was refused", func(t *testing.T) {
		w := newClaimWorld(t, false)
		w.mem.hold(claim("c1"), "run-1")

		resting := claiming(rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"), "c1")
		tooBig := claiming(rest(domain.OrderFAK, domain.SideBuy, "0.50", "1000"), "c1")

		got, err := w.svc.PlaceBatch(ctx, []domain.OrderRequest{tooBig, resting})
		require.NoError(t, err)
		require.Equal(t, domain.OrderRefused, got[0].Order.Status)
		require.Equal(t, domain.OrderOpen, got[1].Order.Status)

		w.svc.RunEnded(ctx, "wf", "run-1")

		e, ok := w.mem.get("c1")
		require.True(t, ok, "the resting one still holds it")
		assert.True(t, e.pending)

		_, err = w.svc.CancelOrders(ctx, ports.CancelRequest{WorkflowID: "wf", OrderID: got[1].Order.ID})
		require.NoError(t, err)

		_, ok = w.mem.get("c1")
		assert.False(t, ok, "neither filled: released")
	})

	t.Run("two orders of one item: one filled counts it, the other refused leaves it", func(t *testing.T) {
		w := newClaimWorld(t, false)
		w.mem.hold(claim("c1"), "run-1")

		fills := claiming(rest(domain.OrderFAK, domain.SideBuy, "0.51", "10"), "c1")
		tooBig := claiming(rest(domain.OrderFAK, domain.SideBuy, "0.50", "1000"), "c1")

		got, err := w.svc.PlaceBatch(ctx, []domain.OrderRequest{fills, tooBig})
		require.NoError(t, err)
		require.Equal(t, domain.OrderFilled, got[0].Order.Status)
		require.Equal(t, domain.OrderRefused, got[1].Order.Status)

		w.svc.RunEnded(ctx, "wf", "run-1")

		e, ok := w.mem.get("c1")
		require.True(t, ok)
		assert.False(t, e.pending, "counted")
	})
}

// A restart: the ledger and node memory persist, a new service takes over.
func TestClaimsOutliveARestart(t *testing.T) {
	ctx := context.Background()
	l, mem, c, f := newLedger(), newClaimMemory(), &movingClock{at: at}, &feed{}

	before := claimService(t, l, mem, c, f, false)

	mem.hold(claim("c1"), "run-1")
	o, err := before.Place(ctx, claiming(rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"), "c1"))
	require.NoError(t, err)
	require.Equal(t, domain.OrderOpen, o.Status)

	// A run the stop cut short: its item placed no order.
	mem.hold(claim("c2"), "run-2")

	// An order that filled, the stop coming before its claim was counted.
	mem.hold(claim("c3"), "run-3")
	filled := domain.PlacedOrder{
		OrderRequest: claiming(order(domain.SideBuy, alice, "4"), "c3"), ID: "o-3", Status: domain.OrderFilled,
		Fills: []domain.OrderFill{{Price: d("0.50"), Shares: d("4"), Dollars: d("2"), At: at.Add(time.Minute)}}, CreatedAt: at,
	}
	require.NoError(t, l.Record(ctx, filled, nil))

	// The server starts again: before any run.
	c.add(2 * time.Hour)
	after := claimService(t, l, mem, c, f, true)
	require.NoError(t, after.RecoverClaims(ctx))

	e1, ok := mem.get("c1")
	require.True(t, ok, "its order rests still: kept")
	assert.True(t, e1.pending)

	_, ok = mem.get("c2")
	assert.False(t, ok, "no run or order holds it: released")

	e3, ok := mem.get("c3")
	require.True(t, ok)
	assert.Equal(t, entry{at: at.Add(time.Minute), until: at.Add(time.Minute + 24*time.Hour)}, e3, "counted as of its fill")

	got, err := l.Order(ctx, "o-3")
	require.NoError(t, err)
	assert.Equal(t, domain.ClaimCounted, got.Claims[0].State)

	// The resting order fills after the restart: it counts.
	f.trade(t, "0.39", "10")

	require.Eventually(t, func() bool {
		e, _ := mem.get("c1")
		return !e.pending
	}, time.Second, time.Millisecond)

	assert.Equal(t, 2, mem.committed())

	t.Run("settled again later, what was cut short", func(t *testing.T) {
		mem.hold(claim("c4"), "")
		ended := filled
		ended.ID, ended.Status, ended.Fills, ended.Claims = "o-4", domain.OrderUnfilled, nil, []domain.Claim{claim("c4")}
		require.NoError(t, l.Record(ctx, ended, nil))

		require.NoError(t, after.SettleClaims(ctx))

		_, ok := mem.get("c4")
		assert.False(t, ok)
		assert.Equal(t, map[domain.ClaimID]bool{"c1": true, "c3": true}, held(mem))
	})
}

// held are the claims memory holds an entry of.
func held(m *claimMemory) map[domain.ClaimID]bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := map[domain.ClaimID]bool{}
	for k := range maps.Keys(m.entries) {
		out[k] = true
	}

	return out
}
