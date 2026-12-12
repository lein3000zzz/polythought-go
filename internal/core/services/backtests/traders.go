package backtests

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/lru"
)

// Traders' past trades, for a backtest's Wallet activity and for what they held as of its
// clock. They are read from Polymarket's Data API a wallet at a time, through the client's
// rate limit and its fair queue, and shared by every backtest: a day that is over does not
// change.

const (
	// traderDaysKept is how many wallet-days of fills are kept for every backtest to share.
	traderDaysKept = 4000
	// heldKept is how many traders' holdings before a time are kept.
	heldKept = 256
	// traderPage is the most fills the Data API serves a page.
	traderPage = 1000
	// maxHeldPages is the furthest back a trader's holdings are read: 100 pages, 100,000
	// fills before a backtest's period. Older ones are left out, and that is flagged.
	maxHeldPages = 100
	// tradesSettle is how long the Data API may take to list a trade: a day is kept only
	// once it ended this long ago.
	tradesSettle = 5 * time.Minute
)

// TraderTrades are traders' past fills, read a wallet-day at a time and shared by every
// backtest, and what each held before a time, rebuilt from them.
type TraderTrades struct {
	reader ports.TradeReader
	now    func() time.Time

	days *lru.Cache[traderDay, []domain.Trade]
	held *lru.Cache[heldAt, *holdings]

	dayCalls  calls[traderDay, []domain.Trade]
	heldCalls calls[heldAt, *holdings]
}

type traderDay struct {
	wallet string // lower case
	day    int64  // days since 1970, UTC
}

type heldAt struct {
	wallet string // lower case
	before int64  // unix nanoseconds
}

func NewTraderTrades(reader ports.TradeReader, now func() time.Time) *TraderTrades {
	if now == nil {
		now = time.Now
	}

	return &TraderTrades{
		reader: reader, now: now,
		days: lru.New[traderDay, []domain.Trade](traderDaysKept), held: lru.New[heldAt, *holdings](heldKept),
	}
}

// Day is a wallet's fills on the UTC day t falls in, the oldest first: read once, shared
// by whoever asks meanwhile, and kept once the day is over.
func (r *TraderTrades) Day(ctx context.Context, wallet domain.WalletAddress, t time.Time) ([]domain.Trade, error) {
	start := t.UTC().Truncate(day)
	key := traderDay{wallet: strings.ToLower(string(wallet)), day: start.Unix() / int64(day/time.Second)}

	if fills, ok := r.days.Get(key); ok {
		return fills, nil
	}

	return r.dayCalls.do(ctx, key, func() ([]domain.Trade, error) {
		fills, _, err := r.read(ctx, ports.TradeFilter{Wallet: wallet, Since: start, Until: start.Add(day - time.Second)}, 0)
		if err != nil {
			return nil, err
		}

		// A day still going, or only just over, is read again next time.
		if !start.Add(day + tradesSettle).After(r.now()) {
			r.days.Put(key, fills)
		}

		return fills, nil
	})
}

// Before is what a wallet held before a time, rebuilt from its fills up to then: from its
// first, or as far back as maxHeldPages reach. Shared, and not to be changed: clone it.
func (r *TraderTrades) Before(ctx context.Context, wallet domain.WalletAddress, before time.Time) (*holdings, error) {
	key := heldAt{wallet: strings.ToLower(string(wallet)), before: before.UnixNano()}

	if h, ok := r.held.Get(key); ok {
		return h, nil
	}

	return r.heldCalls.do(ctx, key, func() (*holdings, error) {
		// Until counts to the second: the last second wholly before the time.
		fills, complete, err := r.read(ctx, ports.TradeFilter{Wallet: wallet, Until: before.Add(-time.Nanosecond)}, maxHeldPages)
		if err != nil {
			return nil, err
		}

		h := newHoldings()
		h.complete = complete

		for _, f := range fills {
			if f.At.Before(before) {
				h.apply(f)
			}
		}

		if len(fills) > 0 {
			h.since = fills[0].At
		}

		r.held.Put(key, h)

		return h, nil
	})
}

// read pages through a wallet's fills, the newest first as the Data API serves them, and
// says them the oldest first, and whether it read them all: at most pages pages, or all
// for 0. Its fills include those of the wallet's resting orders, as Wallet activity's do.
func (r *TraderTrades) read(ctx context.Context, f ports.TradeFilter, pages int) ([]domain.Trade, bool, error) {
	f.Makers, f.Limit = true, traderPage

	var out []domain.Trade

	for n := 0; pages == 0 || n < pages; n++ {
		page, err := r.reader.Trades(ctx, f)
		if err != nil {
			return nil, false, err
		}

		out = append(out, page.Items...)

		if page.NextCursor == "" || len(page.Items) == 0 {
			slices.Reverse(out)
			slices.SortStableFunc(out, func(a, b domain.Trade) int { return a.At.Compare(b.At) })

			return out, true, nil
		}

		f.Cursor = page.NextCursor
	}

	slices.Reverse(out)
	slices.SortStableFunc(out, func(a, b domain.Trade) int { return a.At.Compare(b.At) })

	return out, false, nil
}

// calls has one read of a key at a time, the others asking meanwhile waiting for it.
type calls[K comparable, V any] struct {
	mu     sync.Mutex
	flight map[K]*call[V]
}

type call[V any] struct {
	done chan struct{}
	v    V
	err  error
}

func (c *calls[K, V]) do(ctx context.Context, key K, read func() (V, error)) (V, error) {
	c.mu.Lock()

	if c.flight == nil {
		c.flight = map[K]*call[V]{}
	}

	if f, ok := c.flight[key]; ok {
		c.mu.Unlock()

		select {
		case <-f.done:
			return f.v, f.err
		case <-ctx.Done():
			var zero V
			return zero, ctx.Err()
		}
	}

	f := &call[V]{done: make(chan struct{})}
	c.flight[key] = f
	c.mu.Unlock()

	f.v, f.err = read()

	c.mu.Lock()
	delete(c.flight, key)
	c.mu.Unlock()
	close(f.done)

	return f.v, f.err
}

// holdings are what a trader held, rebuilt from their fills in the order they came: shares
// of each outcome, and what they cost on average.
type holdings struct {
	tokens map[domain.TokenID]*held
	// complete says the fills read reach back to their first, or as far as the Data API
	// serves; since is the first fill read.
	complete bool
	since    time.Time
}

// held is a trader's holding of one outcome.
type held struct {
	market         domain.MarketID
	title, outcome string
	shares, cost   decimal.Decimal
	realized       decimal.Decimal
	oversold       bool // they sold more than their fills show them buying
}

func newHoldings() *holdings {
	return &holdings{tokens: map[domain.TokenID]*held{}, complete: true}
}

// clone is a copy to go on from.
func (h *holdings) clone() *holdings {
	c := &holdings{tokens: make(map[domain.TokenID]*held, len(h.tokens)), complete: h.complete, since: h.since}

	for token, x := range h.tokens {
		copied := *x
		c.tokens[token] = &copied
	}

	return c
}

// apply goes on with one fill: a buy adds shares at its price; a sell takes them off at
// their average cost, what it fetched over that realized. A sell of more than they hold
// takes off what they hold, and is noted: those shares came from somewhere trades do not
// show.
func (h *holdings) apply(f domain.Trade) {
	x := h.tokens[f.TokenID]
	if x == nil {
		x = &held{}
		h.tokens[f.TokenID] = x
	}

	x.market = cmp.Or(f.MarketID, x.market)
	x.title, x.outcome = cmp.Or(f.Title, x.title), cmp.Or(f.Outcome, x.outcome)

	switch f.Side {
	case domain.SideBuy:
		x.shares = x.shares.Add(f.Size)
		x.cost = x.cost.Add(f.Size.Mul(f.Price))
	case domain.SideSell:
		sold := f.Size
		if sold.GreaterThan(x.shares) {
			x.oversold, sold = true, x.shares
		}

		if !sold.IsPositive() {
			return
		}

		left := x.shares.Sub(sold)
		basis := x.cost.Mul(sold).Div(x.shares)
		x.realized = x.realized.Add(sold.Mul(f.Price).Sub(basis))
		x.cost, x.shares = x.cost.Sub(basis), left

		if !left.IsPositive() {
			x.cost = decimal.Zero
		}
	}
}
