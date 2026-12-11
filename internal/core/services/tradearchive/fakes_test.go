package tradearchive_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// fakeFeed is Polymarket's trades of each market, listed newest first, a page at a time,
// with keyset cursors as the Data API's: a cursor goes on after the trade it ended at,
// however many newer trades came since.
type fakeFeed struct {
	mu     sync.Mutex
	trades map[domain.MarketID][]feedTrade // newest first
	seq    int
	size   int // trades a page

	calls []feedCall

	// gate, when set, holds each call until it is closed.
	gate chan struct{}
	// stale refuses every cursor.
	stale bool
	// failAt fails the call of that number, counting from 1; 0 for none.
	failAt int
}

type feedTrade struct {
	domain.Trade
	seq int
}

type feedCall struct {
	market domain.MarketID
	cursor string
	oldest time.Time // the oldest trade the page gave
	newest time.Time
}

var errFeed = errors.New("polymarket down")

func newFeed(size int) *fakeFeed {
	return &fakeFeed{trades: map[domain.MarketID][]feedTrade{}, size: size}
}

// add lists trades of a market, any order.
func (f *fakeFeed) add(trades ...domain.Trade) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, t := range trades {
		f.seq++
		f.trades[t.MarketID] = append(f.trades[t.MarketID], feedTrade{Trade: t, seq: f.seq})
	}

	for m, list := range f.trades {
		slices.SortStableFunc(list, func(a, b feedTrade) int {
			if c := b.At.Compare(a.At); c != 0 {
				return c
			}

			return cmp.Compare(b.seq, a.seq)
		})
		f.trades[m] = list
	}
}

func (f *fakeFeed) MarketTradePage(ctx context.Context, market domain.MarketID, cursor string) (ports.MarketTradePage, error) {
	f.mu.Lock()
	gate := f.gate
	f.mu.Unlock()

	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ports.MarketTradePage{}, ctx.Err()
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	call := feedCall{market: market, cursor: cursor}
	f.calls = append(f.calls, call)

	if f.failAt == len(f.calls) {
		return ports.MarketTradePage{}, errFeed
	}

	list := f.trades[market]
	from := 0

	if cursor != "" {
		if f.stale {
			return ports.MarketTradePage{}, fmt.Errorf("%w: http 400", ports.ErrStaleCursor)
		}

		after, err := strconv.Atoi(strings.TrimPrefix(cursor, "c"))
		if err != nil {
			return ports.MarketTradePage{}, fmt.Errorf("%w: %q", ports.ErrStaleCursor, cursor)
		}

		from = slices.IndexFunc(list, func(t feedTrade) bool { return t.seq == after }) + 1
	}

	end := min(from+f.size, len(list))
	page := ports.MarketTradePage{}

	for _, t := range list[from:end] {
		page.Trades = append(page.Trades, t.Trade)
	}

	if end < len(list) {
		page.Next = "c" + strconv.Itoa(list[end-1].seq)
	}

	if len(page.Trades) > 0 {
		f.calls[len(f.calls)-1].oldest = page.Trades[len(page.Trades)-1].At
		f.calls[len(f.calls)-1].newest = page.Trades[0].At
	}

	return page, nil
}

func (f *fakeFeed) callList() []feedCall {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.calls)
}

func (f *fakeFeed) set(fn func(f *fakeFeed)) {
	f.mu.Lock()
	defer f.mu.Unlock()

	fn(f)
}

// fakeRepo keeps the archive in memory as the Postgres one does: trades by their market,
// second, transaction and place in it, kept once.
type fakeRepo struct {
	mu      sync.Mutex
	now     func() time.Time
	perByte int64 // bytes a trade takes

	markets map[domain.MarketID]*fakeMarket
	spanID  int64
}

type fakeMarket struct {
	trades map[tradeKey]domain.Trade
	spans  map[int64]ports.ArchiveSpan
	readAt time.Time
}

type tradeKey struct {
	at time.Time
	tx string
	n  int
}

func newRepo(now func() time.Time) *fakeRepo {
	return &fakeRepo{now: now, perByte: 100, markets: map[domain.MarketID]*fakeMarket{}}
}

func (r *fakeRepo) Spans(_ context.Context, market domain.MarketID) ([]ports.ArchiveSpan, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.spans(market), nil
}

func (r *fakeRepo) spans(market domain.MarketID) []ports.ArchiveSpan {
	m := r.markets[market]
	if m == nil {
		return nil
	}

	out := make([]ports.ArchiveSpan, 0, len(m.spans))
	for _, s := range m.spans {
		out = append(out, s)
	}

	slices.SortFunc(out, func(a, b ports.ArchiveSpan) int { return a.Since.Compare(b.Since) })

	return out
}

func (r *fakeRepo) SaveFill(_ context.Context, f ports.ArchiveFill) (int64, int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	m := r.markets[f.Market]
	if m == nil {
		m = &fakeMarket{trades: map[tradeKey]domain.Trade{}, spans: map[int64]ports.ArchiveSpan{}, readAt: r.now()}
		r.markets[f.Market] = m
	}

	var added int64

	for _, t := range f.Trades {
		k := tradeKey{at: t.At, tx: t.TxHash, n: t.N}
		if _, ok := m.trades[k]; !ok {
			m.trades[k] = t.Trade
			added++
		}
	}

	var id int64

	if f.Span != nil {
		for _, d := range f.Merged {
			delete(m.spans, d)
		}

		s := *f.Span
		if _, ok := m.spans[s.ID]; s.ID == 0 || !ok {
			r.spanID++
			s.ID = r.spanID
		}

		if s.Since.After(s.Until) {
			return 0, 0, fmt.Errorf("span %v to %v", s.Since, s.Until)
		}

		m.spans[s.ID] = s
		id = s.ID
	}

	return id, added, nil
}

func (r *fakeRepo) Trades(_ context.Context, market domain.MarketID, since, until time.Time, cursor string, limit int) ([]domain.Trade, string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	m := r.markets[market]
	if m == nil {
		return nil, "", nil
	}

	keys := make([]tradeKey, 0, len(m.trades))

	for k := range m.trades {
		if !k.at.Before(since) && !k.at.After(until) {
			keys = append(keys, k)
		}
	}

	slices.SortFunc(keys, compareKeys)

	from := 0

	if cursor != "" {
		after, err := parseKey(cursor)
		if err != nil {
			return nil, "", err
		}

		from, _ = slices.BinarySearchFunc(keys, after, compareKeys)
		if from < len(keys) && keys[from] == after {
			from++
		}
	}

	end := min(from+limit, len(keys))
	out := make([]domain.Trade, 0, end-from)

	for _, k := range keys[from:end] {
		out = append(out, m.trades[k])
	}

	next := ""
	if end < len(keys) {
		last := keys[end-1]
		next = fmt.Sprintf("%d|%s|%d", last.at.Unix(), last.tx, last.n)
	}

	return out, next, nil
}

func compareKeys(a, b tradeKey) int {
	if c := a.at.Compare(b.at); c != 0 {
		return c
	}

	if c := cmp.Compare(a.tx, b.tx); c != 0 {
		return c
	}

	return cmp.Compare(a.n, b.n)
}

func parseKey(s string) (tradeKey, error) {
	parts := strings.Split(s, "|")
	if len(parts) != 3 {
		return tradeKey{}, fmt.Errorf("%w: cursor", domain.ErrInvalidInput)
	}

	sec, _ := strconv.ParseInt(parts[0], 10, 64)
	n, _ := strconv.Atoi(parts[2])

	return tradeKey{at: time.Unix(sec, 0).UTC(), tx: parts[1], n: n}, nil
}

func (r *fakeRepo) Touch(_ context.Context, market domain.MarketID, at time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if m := r.markets[market]; m != nil && m.readAt.Before(at) {
		m.readAt = at
	}

	return nil
}

func (r *fakeRepo) Usage(context.Context) (ports.ArchiveUsage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	u := ports.ArchiveUsage{Markets: int64(len(r.markets))}
	for _, m := range r.markets {
		u.Trades += int64(len(m.trades))
	}

	u.Bytes, u.Disk = u.Trades*r.perByte, u.Trades*r.perByte

	return u, nil
}

func (r *fakeRepo) EvictLeastRead(_ context.Context, except []domain.MarketID) (domain.MarketID, int64, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var (
		pick  domain.MarketID
		found bool
	)

	for id, m := range r.markets {
		if slices.Contains(except, id) {
			continue
		}

		if !found || m.readAt.Before(r.markets[pick].readAt) || (m.readAt.Equal(r.markets[pick].readAt) && id < pick) {
			pick, found = id, true
		}
	}

	if !found {
		return "", 0, false, nil
	}

	n := int64(len(r.markets[pick].trades))
	delete(r.markets, pick)

	return pick, n, true, nil
}

func (r *fakeRepo) Sweep(_ context.Context, before time.Time) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var dropped int64

	for _, m := range r.markets {
		for k := range m.trades {
			if k.at.Before(before) {
				delete(m.trades, k)
				dropped++
			}
		}

		for id, s := range m.spans {
			switch {
			case s.Until.Before(before):
				delete(m.spans, id)
			case s.Since.Before(before):
				s.Since, s.First = before, false
				m.spans[id] = s
			}
		}
	}

	return dropped, nil
}

// held are the market's trades kept, the oldest first.
func (r *fakeRepo) held(market domain.MarketID) []domain.Trade {
	out, _, _ := r.Trades(context.Background(), market, time.Time{}, time.Unix(1<<40, 0), "", 1<<30)
	return out
}

func (r *fakeRepo) has(market domain.MarketID) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	_, ok := r.markets[market]

	return ok
}

// clock is a time that tests move on.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.now = c.now.Add(d)
}

// tradesEvery are a market's trades, one every step from from to to, each in its own
// transaction.
func tradesEvery(market domain.MarketID, from, to time.Time, step time.Duration) []domain.Trade {
	var out []domain.Trade

	for at := from; !at.After(to); at = at.Add(step) {
		out = append(out, trade(market, at, fmt.Sprintf("0x%064x", at.Unix())))
	}

	return out
}

func trade(market domain.MarketID, at time.Time, tx string) domain.Trade {
	return domain.Trade{
		MarketID: market, TokenID: "yes-" + domain.TokenID(market), Outcome: "Yes", Side: domain.SideBuy,
		Price: decimal.RequireFromString("0.5"), Size: decimal.NewFromInt(10),
		Wallet: "0x00000000000000000000000000000000000000aa", At: at.UTC(), TxHash: tx, Title: "Rain?",
	}
}
