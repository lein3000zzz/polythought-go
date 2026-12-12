package trading_test

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
)

// queued is a book with 30 shares bid at 0.40, 8 at 0.39, and 20 offered at 0.60.
func queued(deps *trading.Deps) {
	deps.Books = books{book: domain.OrderBook{
		Asks: []domain.Level{{Price: d("0.60"), Size: d("20")}},
		Bids: []domain.Level{{Price: d("0.40"), Size: d("30")}, {Price: d("0.39"), Size: d("8")}},
	}}
}

// holds gives the workflow 10 shares of t-yes to sell.
func holds(l *ledger) {
	l.accounts["wf"] = domain.PaperAccount{WorkflowID: "wf", OwnerID: "alice", Cash: d("100"), StartedWith: d("100")}
	key := domain.HoldingKey{WorkflowID: "wf", Mode: domain.ModePaper, Trader: alice, TokenID: "t-yes"}
	l.holdings[key] = domain.Holding{WorkflowID: "wf", Mode: domain.ModePaper, Trader: alice, TokenID: "t-yes", Shares: d("10"), Cost: d("4")}
}

// aheadSoon waits for an order to have so many shares ahead of it.
func aheadSoon(t *testing.T, l *ledger, id domain.OrderID, shares string) {
	t.Helper()

	require.Eventually(t, func() bool {
		o, _ := l.Order(context.Background(), id)
		return o.QueueAhead.Valid && o.QueueAhead.Decimal.Equal(d(shares))
	}, time.Second, time.Millisecond, "%s shares ahead", shares)
}

func ahead(t *testing.T, l *ledger, id domain.OrderID) string {
	t.Helper()

	o, err := l.Order(context.Background(), id)
	require.NoError(t, err)
	require.True(t, o.QueueAhead.Valid, "it has a place in the queue")

	return o.QueueAhead.Decimal.String()
}

// level sends the size a level of t-yes's book now has.
func (f *feed) level(t *testing.T, side domain.Side, price, size string) {
	t.Helper()

	f.send(t, "t-yes", domain.BookChanges{MarketID: "0xm", Changes: []domain.LevelChange{
		{TokenID: "t-yes", Side: side, Price: d(price), Size: d(size)},
	}})
}

func TestPaperQueue(t *testing.T) {
	ctx := context.Background()

	t.Run("placed, it is behind what its side of the book has at its price", func(t *testing.T) {
		now := at
		l := newLedger()
		svc := paperService(l, &feed{}, &now, queued)
		holds(l)

		buy, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.4", "10"))
		require.NoError(t, err)
		assert.Equal(t, "30", buy.QueueAhead.Decimal.String(), "the bids at 0.40")
		assert.Equal(t, "30", ahead(t, l, buy.ID), "as recorded")

		sell, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideSell, "0.60", "5"))
		require.NoError(t, err)
		assert.Equal(t, "20", ahead(t, l, sell.ID), "the asks at 0.60")

		req := rest(domain.OrderGTD, domain.SideBuy, "0.45", "10")
		req.Expires = at.Add(30 * time.Minute)
		alone, err := svc.Place(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, "0", ahead(t, l, alone.ID), "no one bids 0.45: first in the queue")

		fak, err := svc.Place(ctx, rest(domain.OrderFAK, domain.SideBuy, "0.40", "10"))
		require.NoError(t, err)
		assert.False(t, fak.QueueAhead.Valid, "a FAK never rests")
	})

	t.Run("trades at its price use up what is ahead, then fill it with what they traded beyond", func(t *testing.T) {
		now := at
		l, f := newLedger(), &feed{}
		svc := paperService(l, f, &now, queued)
		watch(t, svc)

		o, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"))
		require.NoError(t, err)

		f.tradeOn(t, "t-yes", "0.40", "20", domain.SideSell)
		aheadSoon(t, l, o.ID, "10")

		f.tradeOn(t, "t-yes", "0.40", "15", domain.SideSell) // 10 ahead, then 5 of it
		filledSoon(t, l, o.ID, "5")
		assert.Equal(t, "0", ahead(t, l, o.ID))

		f.tradeOn(t, "t-yes", "0.40", "3", "") // its side not given: it counts
		filledSoon(t, l, o.ID, "8")

		got, err := l.Order(ctx, o.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.OrderOpen, got.Status)
		assert.Equal(t, "rests on the book at 0.4, 8 of 10 shares filled", got.Reason)
		require.Len(t, got.Fills, 2)
		assert.Equal(t, "0.4", got.Fills[0].Price.String(), "at its own price")
		assert.True(t, got.Fills[0].Fee.IsZero(), "as a maker")
	})

	t.Run("a trade at its price on the other side of the book does not reach it", func(t *testing.T) {
		now := at
		l, f := newLedger(), &feed{}
		svc := paperService(l, f, &now, queued)
		watch(t, svc)

		o, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"))
		require.NoError(t, err)

		f.tradeOn(t, "t-yes", "0.40", "50", domain.SideBuy) // its taker bought: it took asks
		f.tradeOn(t, "t-yes", "0.40", "32", domain.SideSell)
		filledSoon(t, l, o.ID, "2")
	})

	t.Run("a trade through its price fills it, and nothing is left ahead", func(t *testing.T) {
		now := at
		l, f := newLedger(), &feed{}
		svc := paperService(l, f, &now, queued)
		watch(t, svc)

		o, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"))
		require.NoError(t, err)

		f.tradeOn(t, "t-yes", "0.39", "4", domain.SideBuy)
		filledSoon(t, l, o.ID, "4")
		assert.Equal(t, "0", ahead(t, l, o.ID))
	})

	t.Run("trades on the market's other outcome count as their mirror", func(t *testing.T) {
		now := at
		l, f := newLedger(), &feed{}
		svc := paperService(l, f, &now, queued)
		watch(t, svc)

		o, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"))
		require.NoError(t, err)

		// Selling No at 0.60 is buying Yes at 0.40: it took asks, not the bids at 0.40.
		f.tradeOn(t, "t-no", "0.60", "50", domain.SideSell)
		// Buying No at 0.60 is selling Yes at 0.40: it met the bids there.
		f.tradeOn(t, "t-no", "0.60", "35", domain.SideBuy)
		filledSoon(t, l, o.ID, "5")
		assert.Equal(t, "0", ahead(t, l, o.ID))
	})

	t.Run("orders at one price share a trade, the first placed first", func(t *testing.T) {
		now := at
		l, f := newLedger(), &feed{}
		svc := paperService(l, f, &now, queued)
		watch(t, svc)

		first, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"))
		require.NoError(t, err)
		second, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"))
		require.NoError(t, err)
		eager, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.42", "5"))
		require.NoError(t, err)
		require.Equal(t, domain.OrderOpen, eager.Status)
		heldSoon(t, l, first.ID, second.ID, eager.ID)

		// The trade went through the 0.42 bid first: 43 of it came to 0.40, where 30 were
		// ahead of both orders. The first placed is ahead of the second.
		f.tradeOn(t, "t-yes", "0.40", "48", domain.SideSell)
		filledSoon(t, l, eager.ID, "5")
		filledSoon(t, l, first.ID, "10")
		filledSoon(t, l, second.ID, "3")
	})

	t.Run("a level shrinking under what is ahead cuts it, once settled", func(t *testing.T) {
		c := &setClock{t: at}
		l, f := newLedger(), &feed{}
		svc := paperService(l, f, &c.t, c.use, queued)
		holds(l)
		watch(t, svc)

		o, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"))
		require.NoError(t, err)
		other, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.39", "10"))
		require.NoError(t, err)
		marker, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideSell, "0.70", "10"))
		require.NoError(t, err)
		heldSoon(t, l, o.ID, other.ID, marker.ID)

		// mark waits until the watcher has had all sent before: the marker fills by one.
		marked := 0
		mark := func() {
			marked++
			f.tradeOn(t, "t-yes", "0.70", "1", domain.SideBuy)
			filledSoon(t, l, marker.ID, decimal.NewFromInt(int64(marked)).String())
		}

		f.level(t, domain.SideBuy, "0.40", "12") // some ahead left
		f.level(t, domain.SideBuy, "0.40", "50") // others joined, behind it
		f.level(t, domain.SideSell, "0.40", "1") // the other side
		f.level(t, domain.SideBuy, "0.39", "3")
		mark()
		assert.Equal(t, "30", ahead(t, l, o.ID), "not yet settled")

		c.set(at.Add(2 * time.Second))
		aheadSoon(t, l, o.ID, "12")
		aheadSoon(t, l, other.ID, "3")

		// A fill's new level size comes a moment before its trade: counted once.
		f.level(t, domain.SideBuy, "0.40", "2")
		f.tradeOn(t, "t-yes", "0.40", "10", domain.SideSell)
		f.level(t, domain.SideBuy, "0.39", "1")
		mark()
		assert.Equal(t, "2", ahead(t, l, o.ID), "the trade used up 10 of the 12")

		c.set(at.Add(4 * time.Second))
		aheadSoon(t, l, other.ID, "1")
		mark()
		assert.Equal(t, "2", ahead(t, l, o.ID), "the size after the fill, not 10 less again")
		filledSoon(t, l, o.ID, "0")
	})

	t.Run("what is ahead is kept: after a restart it waits where it was", func(t *testing.T) {
		now := at
		l, f := newLedger(), &feed{}
		svc := paperService(l, f, &now, queued)

		o, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"))
		require.NoError(t, err)

		stop := watchFor(svc)
		f.tradeOn(t, "t-yes", "0.40", "25", domain.SideSell)
		aheadSoon(t, l, o.ID, "5")
		stop()

		f = &feed{}
		watch(t, paperService(l, f, &now, queued))
		f.tradeOn(t, "t-yes", "0.40", "8", domain.SideSell)
		filledSoon(t, l, o.ID, "3")
	})

	t.Run("an order resting from before queues were kept waits for trades through its price", func(t *testing.T) {
		now := at
		l, f := newLedger(), &feed{}
		svc := paperService(l, f, &now, queued)

		o, err := svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.40", "10"))
		require.NoError(t, err)

		l.mu.Lock()
		l.orders[0].QueueAhead = decimal.NullDecimal{}
		l.mu.Unlock()

		watch(t, svc)
		f.tradeOn(t, "t-yes", "0.40", "100", domain.SideSell)
		f.tradeOn(t, "t-yes", "0.39", "2", domain.SideSell)
		filledSoon(t, l, o.ID, "2")

		got, err := l.Order(ctx, o.ID)
		require.NoError(t, err)
		assert.False(t, got.QueueAhead.Valid)
	})

	t.Run("expired, it keeps what was still ahead", func(t *testing.T) {
		c := &setClock{t: at}
		l, f := newLedger(), &feed{}
		svc := paperService(l, f, &c.t, c.use, queued)
		watch(t, svc)

		req := rest(domain.OrderGTD, domain.SideBuy, "0.40", "10")
		req.Expires = at.Add(30 * time.Minute)

		o, err := svc.Place(ctx, req)
		require.NoError(t, err)

		f.tradeOn(t, "t-yes", "0.40", "12", domain.SideSell)
		aheadSoon(t, l, o.ID, "18")

		c.set(req.Expires)
		require.Eventually(t, func() bool {
			got, _ := l.Order(ctx, o.ID)
			return got.Status == domain.OrderExpired
		}, time.Second, time.Millisecond)
		assert.Equal(t, "18", ahead(t, l, o.ID))
	})
}

func TestPaperGTDFillsNothingOnceItsTimeCame(t *testing.T) {
	ctx := context.Background()
	c := &setClock{t: at}
	l, f := newLedger(), &feed{}
	svc := paperService(l, f, &c.t, c.use, queued)
	watch(t, svc)

	req := rest(domain.OrderGTD, domain.SideBuy, "0.40", "10")
	req.Expires = at.Add(30 * time.Minute)

	o, err := svc.Place(ctx, req)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return f.watching("t-yes") }, time.Second, time.Millisecond)

	// The trade may come before the watcher next looks at the time, or after it has let the
	// token go: either way it fills nothing.
	c.set(req.Expires)
	f.offer("t-yes", domain.TradeUpdate{Trade: domain.Trade{MarketID: "0xm", TokenID: "t-yes", Price: d("0.39"), Size: d("5"), Side: domain.SideSell}})

	require.Eventually(t, func() bool {
		got, _ := l.Order(ctx, o.ID)
		return got.Status == domain.OrderExpired
	}, time.Second, time.Millisecond)
	filledSoon(t, l, o.ID, "0")
}

// watchFor keeps the service's paper orders resting until the stop it gives is called.
func watchFor(svc *trading.Service) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() {
		defer close(done)
		svc.RestEvery(ctx, time.Millisecond)
	}()

	return func() {
		cancel()
		<-done
	}
}
