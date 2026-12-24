package trading_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
)

// setClock is a time the test moves while the service reads it.
type setClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *setClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.t
}

func (c *setClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.t = t
}

func (c *setClock) use(d *trading.Deps) { d.Now = c.Now }

// watch keeps the service's paper orders resting until the test ends.
func watch(t *testing.T, svc *trading.Service) {
	t.Helper()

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

// heldSoon waits until the watcher holds the orders, so that an update sent after reaches
// all of them. The feed being watched is not enough: one order on a token is watched
// before the watcher has read the next one placed there. The watcher reads the open paper
// orders, then takes in an update only once it holds what it read. Settle reads them too:
// it must not run while this waits.
func heldSoon(t *testing.T, l *ledger, ids ...domain.OrderID) {
	t.Helper()

	require.Eventually(t, func() bool { return l.wasRead(ids...) }, time.Second, time.Millisecond,
		"the watcher holds the orders")
}

// filledSoon waits for an order to have filled so many shares.
func filledSoon(t *testing.T, l *ledger, id domain.OrderID, shares string) {
	t.Helper()

	require.Eventually(t, func() bool {
		o, _ := l.Order(context.Background(), id)
		got, _, _ := o.Totals()

		return got.Equal(d(shares))
	}, time.Second, time.Millisecond, "%s shares filled", shares)
}

// What could keep resting paper orders from ever filling, each looked at: the watcher's
// subscriptions, a GTD's expiry, the sides, how prices compare, a restart, the feed's cap
// on tokens, and trades Polymarket reports on the market's other outcome.
func TestPaperRestingOrdersReachTheirTrades(t *testing.T) {
	ctx := context.Background()

	t.Run("the watcher subscribes to an order's token, and keeps it while an order rests there", func(t *testing.T) {
		now := at
		l, f := newLedger(), &feed{}
		svc := paperService(l, f, &now)
		watch(t, svc)

		a, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"))
		require.NoError(t, err)
		b, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.41", "10"))
		require.NoError(t, err)

		require.Eventually(t, func() bool { return f.watching("t-yes") }, time.Second, time.Millisecond)

		_, err = svc.Cancel(ctx, owner, "wf", a.ID)
		require.NoError(t, err)
		assert.Never(t, func() bool { return !f.watching("t-yes") }, 30*time.Millisecond, time.Millisecond,
			"another order still rests on it")

		_, err = svc.Cancel(ctx, owner, "wf", b.ID)
		require.NoError(t, err)
		require.Eventually(t, func() bool { return !f.watching("t-yes") }, time.Second, time.Millisecond)
	})

	t.Run("a 30-minute GTD rests its whole time, filling, and expires at its time", func(t *testing.T) {
		c := &setClock{t: at}
		l, f := newLedger(), &feed{}
		svc := paperService(l, f, &c.t, c.use)

		req := rest(domain.OrderGTD, domain.SideBuy, "0.40", "10")
		req.Expires = at.Add(30 * time.Minute)

		o, err := svc.Place(ctx, req)
		require.NoError(t, err)
		require.Equal(t, domain.OrderOpen, o.Status)

		c.set(at.Add(30*time.Minute - time.Second))
		watch(t, svc)

		f.trade(t, "0.39", "4")
		filledSoon(t, l, o.ID, "4")

		got, err := l.Order(ctx, o.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.OrderOpen, got.Status, "a second before its time")

		c.set(at.Add(30 * time.Minute))
		require.Eventually(t, func() bool {
			got, _ := l.Order(ctx, o.ID)
			return got.Status == domain.OrderExpired
		}, time.Second, time.Millisecond)

		got, err = l.Order(ctx, o.ID)
		require.NoError(t, err)
		assert.Equal(t, "expired, 4 of 10 shares filled", got.Reason)
	})

	t.Run("a buy fills on trades below its price, a sell on trades above", func(t *testing.T) {
		now := at
		l, f := newLedger(), &feed{}
		svc := paperService(l, f, &now)
		l.accounts["wf"] = domain.PaperAccount{WorkflowID: "wf", OwnerID: "alice", Cash: d("100"), StartedWith: d("100")}
		key := domain.HoldingKey{WorkflowID: "wf", Mode: domain.ModePaper, Trader: alice, TokenID: "t-yes"}
		l.holdings[key] = domain.Holding{WorkflowID: "wf", Mode: domain.ModePaper, Trader: alice, TokenID: "t-yes", Shares: d("10"), Cost: d("4")}
		watch(t, svc)

		buy, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"))
		require.NoError(t, err)
		sell, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideSell, "0.60", "10"))
		require.NoError(t, err)
		heldSoon(t, l, buy.ID, sell.ID)

		f.trade(t, "0.41", "5") // above the buy, below the sell: neither
		f.trade(t, "0.59", "5")
		f.trade(t, "0.61", "2") // through the sell
		f.trade(t, "0.39", "3") // through the buy

		filledSoon(t, l, sell.ID, "2")
		filledSoon(t, l, buy.ID, "3")
	})

	t.Run("prices compare as decimals, not floats", func(t *testing.T) {
		now := at
		l, f := newLedger(), &feed{}
		svc := paperService(l, f, &now)
		watch(t, svc)

		o, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.4", "10"))
		require.NoError(t, err)

		// As float64 both are 0.4: the first would be at its price, the second not through.
		f.trade(t, "0.40000000000000001", "5") // above it: nothing
		f.trade(t, "0.39999999999999999", "2") // through it

		filledSoon(t, l, o.ID, "2")
	})

	t.Run("after a restart the orders still rest and fill", func(t *testing.T) {
		now := at
		l := newLedger()

		o, err := paperService(l, &feed{}, &now).Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"))
		require.NoError(t, err)

		f := &feed{}
		watch(t, paperService(l, f, &now))

		f.trade(t, "0.39", "4")
		filledSoon(t, l, o.ID, "4")
	})

	t.Run("the feed's cap on tokens a subscription takes", func(t *testing.T) {
		now := at
		l, f := newLedger(), &feed{most: 2}
		svc := paperService(l, f, &now, func(deps *trading.Deps) { deps.FeedChunk = 2 })

		var orders []domain.PlacedOrder

		for _, token := range []domain.TokenID{"t-a", "t-b", "t-c"} {
			req := rest(domain.OrderGTC, domain.SideBuy, "0.40", "10")
			req.TokenID, req.MarketID = token, domain.MarketID("0x"+token)

			o, err := svc.Place(ctx, req)
			require.NoError(t, err)
			require.Equal(t, domain.OrderOpen, o.Status)

			orders = append(orders, o)
		}

		watch(t, svc) // as after a restart: all three tokens at once
		f.tradeOn(t, "t-a", "0.39", "4", "")
		f.tradeOn(t, "t-c", "0.39", "3", "")
		filledSoon(t, l, orders[0].ID, "4")
		filledSoon(t, l, orders[2].ID, "3")
	})

	t.Run("trades Polymarket reports on the market's other outcome", func(t *testing.T) {
		now := at
		l, f := newLedger(), &feed{}
		svc := paperService(l, f, &now)
		watch(t, svc)

		o, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"))
		require.NoError(t, err)

		// A buy of No at 0.61 matched the Yes bids at 0.39, through the order's 0.40. The
		// feed tells of it on No only.
		f.tradeOn(t, "t-no", "0.61", "3", domain.SideBuy)
		filledSoon(t, l, o.ID, "3")
	})
}
