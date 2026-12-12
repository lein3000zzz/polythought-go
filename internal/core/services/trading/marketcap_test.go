package trading_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
)

// fixedRules are rules's, without keeping who asked: safe to share between goroutines.
type fixedRules struct{}

func (fixedRules) TradingRules(_ context.Context, m domain.MarketID) (domain.TradingRules, error) {
	return domain.TradingRules{
		MarketID: m, TickSize: d("0.01"), MinOrderSize: d("5"),
		Fees: domain.FeeSchedule{Rate: d("0.04"), Exponent: d("1")},
	}, nil
}

// slowBooks are books that take a moment to read, as the CLOB's do.
type slowBooks struct{ books }

func (b slowBooks) OrderBooks(ctx context.Context, tokens ...domain.TokenID) ([]domain.OrderBook, error) {
	time.Sleep(5 * time.Millisecond)
	return b.books.OrderBooks(ctx, tokens...)
}

// waitingKeys hold the first live order a moment, after its check and before it is
// recorded: when the cap is the gate's pending alone that keeps a second one out.
type waitingKeys struct {
	keys

	mu      sync.Mutex
	started chan struct{}
	release chan struct{}
	calls   int
}

func (k *waitingKeys) OrderKey(ctx context.Context, owner domain.UserID, w domain.WalletID) (ports.OrderKey, error) {
	k.mu.Lock()
	k.calls++
	first := k.calls == 1
	k.mu.Unlock()

	if first {
		close(k.started)
		<-k.release
	}

	return k.keys.OrderKey(ctx, owner, w)
}

func money(s string) *decimal.Decimal {
	v := d(s)
	return &v
}

// cappedPaper is alice's paper trading, her cap on one market on paper cap, with the
// book's asks at 0.50.
func cappedPaper(cap string, opts ...func(*trading.Deps)) (*trading.Service, *ledger, *users) {
	l := newLedger()
	us := &users{m: map[domain.UserID]domain.User{"alice": {ID: "alice", MarketCaps: domain.MarketCaps{Paper: money(cap)}}}}

	deps := trading.Deps{
		Ledger: l, Rules: fixedRules{}, Markets: markets{}, Workflows: workflows{}, Logger: observability.NoopUtility().Logger,
		Books: books{book: domain.OrderBook{
			Asks: []domain.Level{{Price: d("0.50"), Size: d("1000")}},
			Bids: []domain.Level{{Price: d("0.48"), Size: d("1000")}},
		}},
		PaperBalance: func() decimal.Decimal { return d("100") },
		Now:          func() time.Time { return at },
		Users:        us,
	}

	for _, o := range opts {
		o(&deps)
	}

	return trading.New(deps), l, us
}

func paperBuy(w domain.WorkflowID, shares string) domain.OrderRequest {
	req := order(domain.SideBuy, alice, shares)
	req.WorkflowID, req.Price = w, d("0.50")

	return req
}

// held puts a holding in the books, as an earlier order left it.
func (l *ledger) held(h domain.Holding) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.holdings[h.Key()] = h
}

// statuses counts the orders' statuses.
func statuses(os []domain.PlacedOrder) map[domain.OrderStatus]int {
	out := map[domain.OrderStatus]int{}
	for _, o := range os {
		out[o.Status]++
	}

	return out
}

func TestMarketCap(t *testing.T) {
	ctx := context.Background()

	t.Run("on paper: both outcomes held at cost and resting buys count, in every workflow", func(t *testing.T) {
		svc, l, _ := cappedPaper("10")

		// $4.50 of No in another workflow; Yes bid for in a third: 10 shares at 0.15.
		l.held(domain.Holding{WorkflowID: "wf-2", OwnerID: "alice", Mode: domain.ModePaper, TokenID: "t-no", MarketID: "0xm",
			Shares: d("9"), Cost: d("4.50")})
		require.NoError(t, l.Record(ctx, domain.PlacedOrder{ID: "o-rest", Status: domain.OrderOpen, OrderRequest: domain.OrderRequest{
			WorkflowID: "wf-3", OwnerID: "alice", Mode: domain.ModePaper, MarketID: "0xm", TokenID: "t-yes",
			Side: domain.SideBuy, Type: domain.OrderGTC, Price: d("0.15"), Shares: d("10"),
		}}, nil))

		// What does not count: live, another market, another user, a sell, a holding sold.
		l.held(domain.Holding{WorkflowID: "wf-live", OwnerID: "alice", Mode: domain.ModeLive, TokenID: "t-yes", MarketID: "0xm",
			Shares: d("100"), Cost: d("50")})
		l.held(domain.Holding{WorkflowID: "wf-2", OwnerID: "alice", Mode: domain.ModePaper, TokenID: "t-other", MarketID: "0xother",
			Shares: d("100"), Cost: d("50")})
		l.held(domain.Holding{WorkflowID: "wf-bob", OwnerID: "bob", Mode: domain.ModePaper, TokenID: "t-yes", MarketID: "0xm",
			Shares: d("100"), Cost: d("50")})
		l.held(domain.Holding{WorkflowID: "wf-4", OwnerID: "alice", Mode: domain.ModePaper, TokenID: "t-yes", MarketID: "0xm",
			Shares: d("0"), Cost: d("0"), Realized: d("3")})
		require.NoError(t, l.Record(ctx, domain.PlacedOrder{ID: "o-sell", Status: domain.OrderOpen, OrderRequest: domain.OrderRequest{
			WorkflowID: "wf-2", OwnerID: "alice", Mode: domain.ModePaper, MarketID: "0xm", TokenID: "t-no",
			Side: domain.SideSell, Type: domain.OrderGTC, Price: d("0.90"), Shares: d("9"),
		}}, nil))

		over, err := svc.Place(ctx, paperBuy("wf", "10"))
		require.NoError(t, err)
		assert.Equal(t, domain.OrderRefused, over.Status)
		assert.Equal(t, "$5.00 would go over the $10.00 your workflows together may put in one market on paper, your cap: "+
			"$6.00 in it already, held at cost or in resting buys, $4.00 left", over.Reason)
		assert.Empty(t, l.accounts, "refused before the paper account")

		fits, err := svc.Place(ctx, paperBuy("wf", "8"))
		require.NoError(t, err)
		assert.Equal(t, domain.OrderFilled, fits.Status, "$4.00, to the cap")

		room, err := svc.MarketRoom(ctx, "alice", domain.ModePaper, "0xm")
		require.NoError(t, err)
		assert.True(t, room.HasCap)
		assert.Equal(t, "10.08", room.Used.String(), "the fill at cost, its fee too: a few cents over")
		assert.True(t, room.Left.IsZero())

		again, err := svc.Place(ctx, paperBuy("wf", "5"))
		require.NoError(t, err)
		assert.Equal(t, domain.OrderRefused, again.Status, "nothing left")
	})

	t.Run("a sell always goes, even over the cap", func(t *testing.T) {
		svc, l, us := cappedPaper("100")

		_, err := svc.Place(ctx, paperBuy("wf", "20"))
		require.NoError(t, err)

		us.set(domain.User{ID: "alice", MarketCaps: domain.MarketCaps{Paper: money("1")}})

		sell := paperBuy("wf", "10")
		sell.Side, sell.Price = domain.SideSell, d("0.48")
		sold, err := svc.Place(ctx, sell)
		require.NoError(t, err)
		assert.Equal(t, domain.OrderFilled, sold.Status, "selling makes room")

		buy, err := svc.Place(ctx, paperBuy("wf", "5"))
		require.NoError(t, err)
		assert.Equal(t, domain.OrderRefused, buy.Status)
		assert.Contains(t, buy.Reason, "over the $1.00 your workflows together may put in one market on paper")
		assert.Len(t, l.all(), 3)
	})

	t.Run("no cap: nothing is counted or refused", func(t *testing.T) {
		svc, _, us := cappedPaper("10")
		us.set(domain.User{ID: "alice", MarketCaps: domain.MarketCaps{Live: money("1")}})

		o, err := svc.Place(ctx, paperBuy("wf", "100"))
		require.NoError(t, err)
		assert.Equal(t, domain.OrderFilled, o.Status, "the live cap holds live buys only")

		room, err := svc.MarketRoom(ctx, "alice", domain.ModePaper, "0xm")
		require.NoError(t, err)
		assert.False(t, room.HasCap)
		assert.True(t, room.Left.IsZero())
		assert.Equal(t, "51", room.Used.String(), "what is there is still told")
	})

	t.Run("on paper, workflows buying at once: one gets through", func(t *testing.T) {
		svc, l, _ := cappedPaper("5", func(d *trading.Deps) {
			d.Books = slowBooks{d.Books.(books)}
		})

		const n = 8

		var wg sync.WaitGroup

		placed := make([]domain.PlacedOrder, n)
		for i := range n {
			wg.Go(func() {
				o, err := svc.Place(ctx, paperBuy(domain.WorkflowID("wf-"+string(rune('a'+i))), "10"))
				assert.NoError(t, err)
				placed[i] = o
			})
		}

		wg.Wait()

		assert.Equal(t, map[domain.OrderStatus]int{domain.OrderFilled: 1, domain.OrderRefused: n - 1}, statuses(placed))
		assert.Len(t, l.all(), n)
	})

	t.Run("a batch's buys count those before them", func(t *testing.T) {
		svc, _, _ := cappedPaper("5")

		out, err := svc.PlaceBatch(ctx, []domain.OrderRequest{paperBuy("wf", "6"), paperBuy("wf", "6")})
		require.NoError(t, err)
		require.Len(t, out, 2)
		assert.Equal(t, domain.OrderFilled, out[0].Order.Status)
		assert.Equal(t, domain.OrderRefused, out[1].Order.Status)
		assert.Contains(t, out[1].Order.Reason, "$3.00 would go over the $5.00")
	})
}

// cappedLive is liveService with alice's cap on one market live, from w-1, for the
// workflows wf and others.
func cappedLive(t *testing.T, cap string, opts ...func(*trading.Deps)) (live, *users) {
	t.Helper()

	us := &users{m: map[domain.UserID]domain.User{"alice": {ID: "alice", MarketCaps: domain.MarketCaps{Live: money(cap)}}}}
	l := liveService(t, append([]func(*trading.Deps){func(d *trading.Deps) {
		d.Users, d.Rules = us, fixedRules{}
	}}, opts...)...)

	return l, us
}

func TestLiveMarketCap(t *testing.T) {
	ctx := context.Background()

	t.Run("holdings at cost and pending buys count, paper ones do not; refused before it is sent", func(t *testing.T) {
		l, _ := cappedLive(t, "10")
		l.exchange.placed = ports.LivePlacement{ID: "0xabc", State: ports.LiveDone}

		l.ledger.held(domain.Holding{WorkflowID: "wf-2", OwnerID: "alice", Mode: domain.ModeLive, TokenID: "t-no", MarketID: "0xm",
			Shares: d("10"), Cost: d("4.50")})
		l.ledger.held(domain.Holding{WorkflowID: "wf-paper", OwnerID: "alice", Mode: domain.ModePaper, TokenID: "t-yes", MarketID: "0xm",
			Shares: d("100"), Cost: d("50")})
		require.NoError(t, l.ledger.Record(ctx, domain.PlacedOrder{ID: "o-pending", Status: domain.OrderPending, WalletID: "w-1",
			OrderRequest: domain.OrderRequest{
				WorkflowID: "wf-3", OwnerID: "alice", Mode: domain.ModeLive, MarketID: "0xm", TokenID: "t-yes",
				Side: domain.SideBuy, Type: domain.OrderFAK, Price: d("0.60"), Dollars: d("3"),
			}}, nil))

		over, err := l.svc.Place(ctx, liveBuy("10"))
		require.NoError(t, err)
		assert.Equal(t, domain.OrderRefused, over.Status)
		assert.Equal(t, "$5.00 would go over the $10.00 your workflows together may put in one market live, your cap: "+
			"$7.50 in it already, held at cost or in resting buys, $2.50 left", over.Reason)
		assert.Zero(t, l.exchange.sentCount())

		fits, err := l.svc.Place(ctx, liveBuy("5"))
		require.NoError(t, err)
		assert.NotEqual(t, domain.OrderRefused, fits.Status, "$2.50, to the cap")
		assert.Equal(t, 1, l.exchange.sentCount())
	})

	t.Run("a live sell goes over the cap", func(t *testing.T) {
		l, _ := cappedLive(t, "1")
		l.exchange.placed = ports.LivePlacement{ID: "0xabc", State: ports.LiveDone}
		l.ledger.held(domain.Holding{WorkflowID: "wf", OwnerID: "alice", Mode: domain.ModeLive, Trader: alice, TokenID: "t-yes",
			MarketID: "0xm", Shares: d("10"), Cost: d("5")})

		sell := liveBuy("10")
		sell.Side = domain.SideSell
		o, err := l.svc.Place(ctx, sell)
		require.NoError(t, err)
		assert.NotEqual(t, domain.OrderRefused, o.Status)
		assert.Equal(t, 1, l.exchange.sentCount())
	})

	t.Run("a buy checked but not recorded yet holds its part of the cap", func(t *testing.T) {
		k := &waitingKeys{started: make(chan struct{}), release: make(chan struct{})}
		l, _ := cappedLive(t, "5", func(d *trading.Deps) { d.Keys = k })
		l.exchange.placed = ports.LivePlacement{ID: "0xabc", State: ports.LiveResting}
		l.repo.m["wf-2"] = domain.WorkflowTrading{WorkflowID: "wf-2", Mode: domain.ModeLive, WalletID: "w-1"}

		first := make(chan domain.PlacedOrder)

		go func() {
			o, err := l.svc.Place(ctx, rest(domain.OrderGTC, domain.SideBuy, "0.50", "10"))
			assert.NoError(t, err)
			first <- o
		}()

		<-k.started

		other := rest(domain.OrderGTC, domain.SideBuy, "0.50", "6")
		other.WorkflowID = "wf-2"
		second, err := l.svc.Place(ctx, other)
		require.NoError(t, err)
		assert.Equal(t, domain.OrderRefused, second.Status, "not in the books yet, but on its way")
		assert.Contains(t, second.Reason, "$5.00 in it already")

		close(k.release)
		assert.Equal(t, domain.OrderOpen, (<-first).Status)

		third, err := l.svc.Place(ctx, other)
		require.NoError(t, err)
		assert.Equal(t, domain.OrderRefused, third.Status, "now it rests in the books")
		assert.Equal(t, 1, l.exchange.sentCount())
	})

	t.Run("a buy refused on the way gives its part back", func(t *testing.T) {
		l, _ := cappedLive(t, "5")
		l.exchange.placed = ports.LivePlacement{ID: "0xabc", State: ports.LiveDone}

		o, err := l.svc.Place(ctx, liveBuy("10"))
		require.NoError(t, err)
		assert.Equal(t, domain.OrderUnfilled, o.Status)

		again, err := l.svc.Place(ctx, liveBuy("10"))
		require.NoError(t, err)
		assert.NotEqual(t, domain.OrderRefused, again.Status, "the first spent nothing")
	})

	t.Run("workflows buying at once: one gets through", func(t *testing.T) {
		l, _ := cappedLive(t, "5")
		l.exchange.placed = ports.LivePlacement{ID: "0xabc", State: ports.LiveResting}

		const n = 8

		for i := range n {
			w := domain.WorkflowID("wf-" + string(rune('a'+i)))
			l.repo.m[w] = domain.WorkflowTrading{WorkflowID: w, Mode: domain.ModeLive, WalletID: "w-1"}
		}

		var wg sync.WaitGroup

		placed := make([]domain.PlacedOrder, n)
		for i := range n {
			wg.Go(func() {
				req := rest(domain.OrderGTC, domain.SideBuy, "0.50", "10")
				req.WorkflowID = domain.WorkflowID("wf-" + string(rune('a'+i)))
				o, err := l.svc.Place(ctx, req)
				assert.NoError(t, err)
				placed[i] = o
			})
		}

		wg.Wait()

		assert.Equal(t, map[domain.OrderStatus]int{domain.OrderOpen: 1, domain.OrderRefused: n - 1}, statuses(placed))
		assert.Equal(t, 1, l.exchange.sentCount())
	})

	t.Run("a live batch's buys count those before them", func(t *testing.T) {
		l, _ := cappedLive(t, "5")
		l.exchange.placed = ports.LivePlacement{State: ports.LiveResting}

		first, second := rest(domain.OrderGTC, domain.SideBuy, "0.50", "6"), rest(domain.OrderGTC, domain.SideBuy, "0.50", "6")
		out, err := l.svc.PlaceBatch(ctx, []domain.OrderRequest{first, second})
		require.NoError(t, err)
		require.Len(t, out, 2)
		assert.Equal(t, domain.OrderOpen, out[0].Order.Status)
		assert.Equal(t, domain.OrderRefused, out[1].Order.Status)
		assert.Contains(t, out[1].Order.Reason, "$3.00 in it already")
		require.Len(t, l.exchange.batches, 1)
		assert.Len(t, l.exchange.batches[0], 1, "only the first sent")
	})
}

func TestHoldingsAcross(t *testing.T) {
	ctx := context.Background()
	svc, l, _ := cappedPaper("40")

	l.held(domain.Holding{WorkflowID: "wf-1", OwnerID: "alice", Mode: domain.ModePaper, Trader: alice, TokenID: "t-yes", MarketID: "0xm",
		Shares: d("10"), Cost: d("5.10")})
	l.held(domain.Holding{WorkflowID: "wf-1", OwnerID: "alice", Mode: domain.ModePaper, Trader: bob, TokenID: "t-yes", MarketID: "0xm",
		Shares: d("4"), Cost: d("2")})
	l.held(domain.Holding{WorkflowID: "wf-2", OwnerID: "alice", Mode: domain.ModePaper, TokenID: "t-yes", MarketID: "0xm",
		Shares: d("6"), Cost: d("3")})
	l.held(domain.Holding{WorkflowID: "wf-2", OwnerID: "alice", Mode: domain.ModePaper, TokenID: "t-b", MarketID: "0xb",
		Shares: d("1"), Cost: d("0.5")})
	l.held(domain.Holding{WorkflowID: "wf-3", OwnerID: "alice", Mode: domain.ModeLive, TokenID: "t-yes", MarketID: "0xm",
		Shares: d("50"), Cost: d("25")})
	require.NoError(t, l.Record(ctx, domain.PlacedOrder{ID: "o-1", Status: domain.OrderOpen, OrderRequest: domain.OrderRequest{
		WorkflowID: "wf-3", OwnerID: "alice", Mode: domain.ModePaper, MarketID: "0xm", TokenID: "t-no",
		Side: domain.SideBuy, Type: domain.OrderGTC, Price: d("0.40"), Shares: d("10"),
	}, Fills: []domain.OrderFill{{Price: d("0.40"), Shares: d("4"), Dollars: d("1.6")}}}, nil))

	got, err := svc.HoldingsAcross(ctx, "alice", domain.ModePaper, "")
	require.NoError(t, err)
	require.Len(t, got, 3)

	assert.Equal(t, domain.MarketID("0xb"), got[0].Market)

	no := got[1]
	assert.Equal(t, domain.TokenID("t-no"), no.Token)
	assert.True(t, no.Shares.IsZero())
	assert.Equal(t, "6", no.RestingShares.String())
	assert.Equal(t, "2.4", no.Resting.String())
	require.Len(t, no.Workflows, 1)
	assert.Equal(t, ports.MarketHolder{WorkflowID: "wf-3", Name: "Copy wf-3"},
		ports.MarketHolder{WorkflowID: no.Workflows[0].WorkflowID, Name: no.Workflows[0].Name, Deleted: no.Workflows[0].Deleted})
	assert.Equal(t, "6", no.Workflows[0].RestingShares.String())
	assert.Equal(t, "2.4", no.Workflows[0].Resting.String())

	yes := got[2]
	assert.Equal(t, domain.TokenID("t-yes"), yes.Token)
	assert.Equal(t, "20", yes.Shares.String(), "every trader's copies, every workflow's; not live")
	assert.Equal(t, "10.1", yes.Cost.String())
	require.Len(t, yes.Workflows, 2)
	assert.Equal(t, "14", yes.Workflows[0].Shares.String(), "wf-1's two traders together")
	assert.Equal(t, domain.WorkflowID("wf-2"), yes.Workflows[1].WorkflowID)

	one, err := svc.HoldingsAcross(ctx, "alice", domain.ModePaper, "0xb")
	require.NoError(t, err)
	require.Len(t, one, 1)
	assert.Equal(t, "0.5", one[0].Cost.String())

	room, err := svc.MarketRoom(ctx, "alice", domain.ModePaper, "0xm")
	require.NoError(t, err)
	assert.Equal(t, domain.ModePaper, room.Mode)
	assert.Equal(t, domain.MarketID("0xm"), room.Market)
	assert.True(t, room.HasCap)
	assert.Equal(t, []string{"40", "10.1", "2.4", "12.5", "27.5"},
		[]string{room.Cap.String(), room.Held.String(), room.Resting.String(), room.Used.String(), room.Left.String()})
}
