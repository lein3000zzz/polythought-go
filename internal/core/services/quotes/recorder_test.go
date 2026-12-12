package quotes

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

const waitFor = 3 * time.Second

var start = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func lvl(price, size string) domain.Level {
	l := domain.Level{Price: d(price)}
	if size != "" {
		l.Size = d(size)
	}

	return l
}

// clock is the fake time the recorder reads.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.t
}

func (c *clock) add(dur time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.t = c.t.Add(dur)
}

// fakeFeed stands in for the market hub, logging what was subscribed and closed in order.
type fakeFeed struct {
	mu   sync.Mutex
	subs []*fakeSub
	log  []string
	fail error
}

type fakeSub struct {
	feed    *fakeFeed
	tokens  []domain.TokenID
	updates chan domain.MarketUpdate
	once    sync.Once
	closed  bool
}

func (f *fakeFeed) Subscribe(_ context.Context, tokens []domain.TokenID) (ports.FeedSubscription, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.fail != nil {
		return nil, f.fail
	}

	s := &fakeSub{feed: f, tokens: slices.Clone(tokens), updates: make(chan domain.MarketUpdate)}
	f.subs = append(f.subs, s)
	f.log = append(f.log, "subscribe "+join(tokens))

	return s, nil
}

func (s *fakeSub) Updates() <-chan domain.MarketUpdate { return s.updates }

func (s *fakeSub) Close() {
	s.once.Do(func() {
		s.feed.mu.Lock()
		defer s.feed.mu.Unlock()

		s.closed = true
		s.feed.log = append(s.feed.log, "close "+join(s.tokens))
		close(s.updates)
	})
}

// watching are the tokens of the subscriptions open, each once, sorted.
func (f *fakeFeed) watching() []domain.TokenID {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out []domain.TokenID

	for _, s := range f.subs {
		if !s.closed {
			out = append(out, s.tokens...)
		}
	}

	slices.Sort(out)

	return slices.Compact(out)
}

func (f *fakeFeed) open() []*fakeSub {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out []*fakeSub

	for _, s := range f.subs {
		if !s.closed {
			out = append(out, s)
		}
	}

	return out
}

func (f *fakeFeed) ops() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.log)
}

func join(tokens []domain.TokenID) string {
	s := make([]string, len(tokens))
	for i, t := range tokens {
		s[i] = string(t)
	}

	return strings.Join(s, ",")
}

// fakeRepo keeps what was saved, a batch at a time.
type fakeRepo struct {
	mu     sync.Mutex
	saves  [][]domain.Quote
	fail   error
	before time.Time
}

func (f *fakeRepo) SaveQuotes(_ context.Context, quotes []domain.Quote) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.fail != nil {
		return f.fail
	}

	f.saves = append(f.saves, slices.Clone(quotes))

	return nil
}

func (f *fakeRepo) Quotes(context.Context, domain.TokenID, time.Time, time.Time) ([]domain.Quote, error) {
	return nil, nil
}

func (f *fakeRepo) QuoteAt(context.Context, domain.TokenID, time.Time) (domain.Quote, error) {
	return domain.Quote{}, domain.ErrNotFound
}

func (f *fakeRepo) SweepQuotes(_ context.Context, before time.Time) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.before = before

	return 3, nil
}

// last is the batch saved last, by token, and how many batches there were.
func (f *fakeRepo) last() (map[domain.TokenID]domain.Quote, int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := map[domain.TokenID]domain.Quote{}
	if len(f.saves) == 0 {
		return out, 0
	}

	for _, q := range f.saves[len(f.saves)-1] {
		out[q.TokenID] = q
	}

	return out, len(f.saves)
}

// fakeBooks knows the books of some tokens; the others the market does not know.
type fakeBooks struct {
	mu    sync.Mutex
	books map[domain.TokenID]domain.OrderBook
	asked [][]domain.TokenID
}

func (f *fakeBooks) OrderBooks(_ context.Context, tokens ...domain.TokenID) ([]domain.OrderBook, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.asked = append(f.asked, slices.Clone(tokens))

	var out []domain.OrderBook

	for _, t := range tokens {
		if b, ok := f.books[t]; ok {
			out = append(out, b)
		}
	}

	return out, nil
}

type fakeOrders map[domain.TokenID]time.Time

func (f fakeOrders) TokensOrdered(context.Context, time.Time) (map[domain.TokenID]time.Time, error) {
	return f, nil
}

// fakeLedger records orders, refusing those of a token named "refused".
type fakeLedger struct {
	ports.Ledger
}

func (fakeLedger) Record(_ context.Context, o domain.PlacedOrder, _ *ports.LedgerChange) error {
	if o.TokenID == "refused" {
		return errors.New("database down")
	}

	return nil
}

type fixture struct {
	r     *Recorder
	hub   *fakeFeed
	repo  *fakeRepo
	books *fakeBooks
	clock *clock

	mu       sync.Mutex
	settings Settings
}

func newFixture(t *testing.T, s Settings, chunk int) *fixture {
	t.Helper()

	f := &fixture{
		hub: &fakeFeed{}, repo: &fakeRepo{}, clock: &clock{t: start}, settings: s,
		books: &fakeBooks{books: map[domain.TokenID]domain.OrderBook{}},
	}

	f.r = New(Deps{
		Feed: f.hub, Books: f.books, Repo: f.repo,
		Settings: func() Settings {
			f.mu.Lock()
			defer f.mu.Unlock()

			return f.settings
		},
		Logger: logging.Noop(),
		Now:    f.clock.now,
		Chunk:  chunk,
	})

	t.Cleanup(f.r.stop)

	return f
}

func (f *fixture) set(s Settings) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.settings = s
}

func on(max int) Settings { return Settings{On: true, MaxTokens: max, Keep: 90 * 24 * time.Hour} }

func tokens(ids ...string) []domain.TokenID {
	out := make([]domain.TokenID, len(ids))
	for i, id := range ids {
		out[i] = domain.TokenID(id)
	}

	return out
}

func TestTokensInUse(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("a book read keeps its token in use two days, unknown tokens never", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t, on(10), 0)
		f.books.books["a"] = domain.OrderBook{TokenID: "a"}

		_, err := f.r.Books(f.books).OrderBooks(ctx, "a", "nowhere")
		require.NoError(t, err)

		f.r.Reconcile(ctx)
		assert.Equal(t, tokens("a"), f.hub.watching())

		f.clock.add(UsedFor - time.Minute)
		f.r.Reconcile(ctx)
		assert.Equal(t, tokens("a"), f.hub.watching(), "still in use")

		f.clock.add(time.Minute)
		f.r.Reconcile(ctx)
		assert.Empty(t, f.hub.watching(), "aged out")
	})

	t.Run("a watched token is in use while watched, and two days after", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t, on(10), 0)
		workflows := f.r.Feed(&fakeFeed{})

		sub, err := workflows.Subscribe(ctx, tokens("w", "w"))
		require.NoError(t, err)

		f.r.Reconcile(ctx)
		assert.Equal(t, tokens("w"), f.hub.watching())

		f.clock.add(30 * 24 * time.Hour)
		f.r.Reconcile(ctx)
		assert.Equal(t, tokens("w"), f.hub.watching(), "held however long it is watched")

		sub.Close()
		sub.Close()

		f.clock.add(UsedFor - time.Minute)
		f.r.Reconcile(ctx)
		assert.Equal(t, tokens("w"), f.hub.watching())

		f.clock.add(time.Minute)
		f.r.Reconcile(ctx)
		assert.Empty(t, f.hub.watching())
	})

	t.Run("a watch ends with its context too", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t, on(10), 0)

		wctx, cancel := context.WithCancel(ctx)
		_, err := f.r.Feed(&fakeFeed{}).Subscribe(wctx, tokens("w"))
		require.NoError(t, err)

		cancel()

		require.Eventually(t, func() bool {
			f.r.mu.Lock()
			defer f.r.mu.Unlock()

			return f.r.used["w"].held == 0
		}, waitFor, time.Millisecond)
	})

	t.Run("an order keeps its token in use seven days; settlements and failed records do not", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t, on(10), 0)
		ledger := f.r.Ledger(fakeLedger{})

		order := func(token domain.TokenID, typ domain.OrderType, at time.Time) domain.PlacedOrder {
			return domain.PlacedOrder{OrderRequest: domain.OrderRequest{TokenID: token, Type: typ}, CreatedAt: at}
		}

		require.NoError(t, ledger.Record(ctx, order("o", domain.OrderFAK, start), nil))
		require.NoError(t, ledger.Record(ctx, order("s", domain.OrderSettle, start), nil))
		require.Error(t, ledger.Record(ctx, order("refused", domain.OrderGTC, start), nil))

		f.r.Reconcile(ctx)
		assert.Equal(t, tokens("o"), f.hub.watching())

		f.clock.add(OrderedFor - time.Minute)
		f.r.Reconcile(ctx)
		assert.Equal(t, tokens("o"), f.hub.watching())

		f.clock.add(time.Minute)
		f.r.Reconcile(ctx)
		assert.Empty(t, f.hub.watching())
	})

	t.Run("the tokens ordered lately are read as it starts", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t, on(10), 0)
		f.r.d.Orders = fakeOrders{"old": start.Add(-OrderedFor), "new": start.Add(-time.Hour)}

		f.r.seed(ctx)
		f.r.Reconcile(ctx)
		assert.Equal(t, tokens("new"), f.hub.watching(), "an order a week old is too old")
	})
}

func TestQuotesAMinute(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	f := newFixture(t, on(10), 0)
	f.r.Used("a", "b")
	f.r.Reconcile(ctx)

	at := func(sec int) time.Time { return start.Add(time.Duration(sec) * time.Second) }

	// Prices and sizes as exact as the market gives them.
	f.r.apply(domain.BookSnapshot{OrderBook: domain.OrderBook{
		TokenID: "a", At: at(1),
		Bids: []domain.Level{lvl("0.123", "1234.567891"), lvl("0.1", "5")},
		Asks: []domain.Level{lvl("0.987", "0.000001")},
	}})
	f.r.apply(domain.BookChanges{At: at(20), Changes: []domain.LevelChange{
		{TokenID: "a", Side: domain.SideBuy, Price: d("0.124"), Size: d("10"), BestBid: d("0.124"), BestAsk: d("0.987")},
		{TokenID: "other", Side: domain.SideBuy, Price: d("0.5"), Size: d("1"), BestBid: d("0.5"), BestAsk: d("0.6")},
	}})
	f.r.apply(domain.BookChanges{At: at(40), Changes: []domain.LevelChange{
		{TokenID: "a", Side: domain.SideBuy, Price: d("0.11"), Size: d("7"), BestBid: d("0.124"), BestAsk: d("0.987")},
	}})

	f.r.Flush(ctx)

	saved, batches := f.repo.last()
	require.Equal(t, 1, batches)
	require.Len(t, saved, 1, "b had no quote, the other token is not recorded")

	q := saved["a"]
	assert.Equal(t, at(40), q.At, "the minute's last")
	assert.Equal(t, "0.124", q.Bid.Price.String())
	assert.Equal(t, "10", q.Bid.Size.String(), "the size at best, kept as the best stayed")
	assert.Equal(t, "0.987", q.Ask.Price.String())
	assert.Equal(t, "0.000001", q.Ask.Size.String())

	t.Run("nothing changed, nothing written", func(t *testing.T) {
		f.clock.add(time.Minute)
		f.r.Flush(ctx)

		_, batches := f.repo.last()
		assert.Equal(t, 1, batches)
	})

	t.Run("changed and back within a minute, nothing written", func(t *testing.T) {
		f.r.apply(domain.BookChanges{At: at(70), Changes: []domain.LevelChange{
			{TokenID: "a", Side: domain.SideBuy, Price: d("0.124"), Size: d("20"), BestBid: d("0.124"), BestAsk: d("0.987")},
		}})
		f.r.apply(domain.BookChanges{At: at(80), Changes: []domain.LevelChange{
			{TokenID: "a", Side: domain.SideBuy, Price: d("0.124"), Size: d("10"), BestBid: d("0.124"), BestAsk: d("0.987")},
		}})
		f.r.Flush(ctx)

		_, batches := f.repo.last()
		assert.Equal(t, 1, batches)
	})

	t.Run("an older update than the quote kept is ignored", func(t *testing.T) {
		f.r.apply(domain.QuoteUpdate{TokenID: "a", BestBid: d("0.3"), BestAsk: d("0.987"), At: at(10)})
		f.r.Flush(ctx)

		_, batches := f.repo.last()
		assert.Equal(t, 1, batches)
	})

	t.Run("a side emptied is written as none", func(t *testing.T) {
		f.r.apply(domain.BookChanges{At: at(130), Changes: []domain.LevelChange{
			{TokenID: "a", Side: domain.SideSell, Price: d("0.987"), Size: d("0"), BestBid: d("0.124"), BestAsk: d("0")},
		}})
		f.r.Flush(ctx)

		saved, batches := f.repo.last()
		require.Equal(t, 2, batches)
		assert.True(t, saved["a"].Ask.Price.IsZero())
		assert.True(t, saved["a"].Ask.Size.IsZero())
		assert.Equal(t, "10", saved["a"].Bid.Size.String())
	})

	t.Run("a failed write is tried again", func(t *testing.T) {
		f.r.apply(domain.QuoteUpdate{TokenID: "b", BestBid: d("0.4"), BestAsk: d("0.6"), At: at(150)})

		f.repo.mu.Lock()
		f.repo.fail = errors.New("database down")
		f.repo.mu.Unlock()

		f.r.Flush(ctx)

		f.repo.mu.Lock()
		f.repo.fail = nil
		f.repo.mu.Unlock()

		f.r.Flush(ctx)

		saved, batches := f.repo.last()
		require.Equal(t, 3, batches)
		assert.Equal(t, "0.4", saved["b"].Bid.Price.String())
		assert.True(t, saved["b"].Bid.Size.IsZero(), "the feed did not say the size")
	})
}

func TestBest(t *testing.T) {
	t.Parallel()

	before := lvl("0.5", "100")

	tests := []struct {
		name   string
		price  string
		change domain.LevelChange
		side   domain.Side
		want   domain.Level
	}{
		{"the best level changed", "0.5", domain.LevelChange{Side: domain.SideBuy, Price: d("0.5"), Size: d("80")}, domain.SideBuy, lvl("0.5", "80")},
		{"another level changed", "0.5", domain.LevelChange{Side: domain.SideBuy, Price: d("0.4"), Size: d("3")}, domain.SideBuy, lvl("0.5", "100")},
		{"the other side's level at the price", "0.5", domain.LevelChange{Side: domain.SideSell, Price: d("0.5"), Size: d("3")}, domain.SideBuy, lvl("0.5", "100")},
		{"a better level came", "0.51", domain.LevelChange{Side: domain.SideBuy, Price: d("0.51"), Size: d("2")}, domain.SideBuy, lvl("0.51", "2")},
		{"the best level went", "0.49", domain.LevelChange{Side: domain.SideBuy, Price: d("0.5"), Size: d("0")}, domain.SideBuy, lvl("0.49", "")},
		{"the side emptied", "0", domain.LevelChange{Side: domain.SideBuy, Price: d("0.5"), Size: d("0")}, domain.SideBuy, domain.Level{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := best(before, d(tt.price), tt.change, tt.side)
			assert.True(t, tt.want.Price.Equal(got.Price), "price %s", got.Price)
			assert.True(t, tt.want.Size.Equal(got.Size), "size %s", got.Size)
		})
	}
}

func TestCap(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	f := newFixture(t, on(2), 0)

	_, err := f.r.Feed(&fakeFeed{}).Subscribe(ctx, tokens("watched"))
	require.NoError(t, err)

	f.r.Used("old")
	f.clock.add(time.Minute)
	f.r.Used("new")

	f.r.Reconcile(ctx)
	assert.Equal(t, tokens("new", "watched"), f.hub.watching(), "the watched first, then those used last")

	f.set(on(3))
	f.r.Reconcile(ctx)
	assert.Equal(t, tokens("new", "old", "watched"), f.hub.watching())

	f.set(on(1))
	f.r.Reconcile(ctx)
	assert.Equal(t, tokens("watched"), f.hub.watching())

	t.Run("far past the cap, the tokens used longest ago are forgotten", func(t *testing.T) {
		f.set(on(1))

		for i := range 3 * usedPerRecorded {
			f.clock.add(time.Second)
			f.r.Used(domain.TokenID(rune('A' + i)))
		}

		f.r.Reconcile(ctx)

		f.r.mu.Lock()
		defer f.r.mu.Unlock()

		assert.Len(t, f.r.used, usedPerRecorded)
		assert.Contains(t, f.r.used, domain.TokenID("watched"))
	})
}

func TestChunks(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	f := newFixture(t, on(10), 2)
	f.r.Used("a", "b", "c")
	f.r.Reconcile(ctx)

	require.Len(t, f.hub.open(), 2)
	assert.Equal(t, tokens("a", "b", "c"), f.hub.watching())

	// b goes: a moves to a new subscription, made before its old one closes, so the hub
	// never stops watching it in between.
	f.clock.add(time.Hour)
	f.r.Used("a", "c")
	f.r.mu.Lock()
	f.r.used["b"].until = f.clock.now()
	f.r.mu.Unlock()

	f.r.Reconcile(ctx)
	assert.Equal(t, tokens("a", "c"), f.hub.watching())

	ops := f.hub.ops()
	assert.Equal(t, []string{"subscribe a,b", "subscribe c", "subscribe a", "close a,b"}, ops)

	t.Run("a subscription refused is tried again", func(t *testing.T) {
		f.hub.mu.Lock()
		f.hub.fail = errors.New("hub stopping")
		f.hub.mu.Unlock()

		f.r.Used("d")
		f.r.Reconcile(ctx)
		assert.Equal(t, tokens("a", "c"), f.hub.watching())

		f.hub.mu.Lock()
		f.hub.fail = nil
		f.hub.mu.Unlock()

		f.r.Reconcile(ctx)
		assert.Equal(t, tokens("a", "c", "d"), f.hub.watching())
	})
}

func TestFirstQuotes(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	f := newFixture(t, on(10), 0)
	f.books.books["quiet"] = domain.OrderBook{
		TokenID: "quiet", At: start, Bids: []domain.Level{lvl("0.1", "50")}, Asks: []domain.Level{lvl("0.9", "60")},
	}

	f.r.Used("quiet")
	f.r.Reconcile(ctx)
	f.r.Reconcile(ctx)

	f.books.mu.Lock()
	assert.Equal(t, [][]domain.TokenID{tokens("quiet")}, f.books.asked, "read once, as its recording starts")
	f.books.mu.Unlock()

	f.r.Flush(ctx)

	saved, _ := f.repo.last()
	assert.Equal(t, "0.1", saved["quiet"].Bid.Price.String())
	assert.Equal(t, "60", saved["quiet"].Ask.Size.String())
}

func TestUpdatesFromTheFeed(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	f := newFixture(t, on(10), 0)
	f.r.Used("a")
	f.r.Reconcile(ctx)

	subs := f.hub.open()
	require.Len(t, subs, 1)

	subs[0].updates <- domain.QuoteUpdate{TokenID: "a", BestBid: d("0.45"), BestAsk: d("0.55"), At: start}

	require.Eventually(t, func() bool {
		f.r.Flush(ctx)

		saved, _ := f.repo.last()

		return saved["a"].Bid.Price.Equal(d("0.45"))
	}, waitFor, time.Millisecond)
}

func TestRecordingOff(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	f := newFixture(t, Settings{On: false, MaxTokens: 10}, 0)
	f.books.books["a"] = domain.OrderBook{TokenID: "a", At: start, Bids: []domain.Level{lvl("0.4", "1")}}

	_, err := f.r.Books(f.books).OrderBooks(ctx, "a")
	require.NoError(t, err)
	f.r.Used("b")

	f.r.Reconcile(ctx)
	f.r.apply(domain.QuoteUpdate{TokenID: "a", BestBid: d("0.45"), BestAsk: d("0.55"), At: start})
	f.r.Flush(ctx)

	assert.Empty(t, f.hub.ops(), "nothing subscribed")

	_, batches := f.repo.last()
	assert.Zero(t, batches, "nothing written")

	t.Run("on, it records what is in use", func(t *testing.T) {
		f.set(on(10))
		f.r.Reconcile(ctx)
		assert.Equal(t, tokens("a", "b"), f.hub.watching())

		f.r.Flush(ctx)

		_, batches := f.repo.last()
		assert.Equal(t, 1, batches)
	})

	t.Run("off again, it stops, writing what changed first", func(t *testing.T) {
		f.r.apply(domain.QuoteUpdate{TokenID: "a", BestBid: d("0.46"), BestAsk: d("0.55"), At: start.Add(time.Second)})

		f.set(Settings{On: false, MaxTokens: 10})
		f.r.Reconcile(ctx)
		assert.Empty(t, f.hub.watching())

		f.r.Flush(ctx)

		saved, batches := f.repo.last()
		require.Equal(t, 2, batches)
		assert.Equal(t, "0.46", saved["a"].Bid.Price.String())

		f.r.apply(domain.QuoteUpdate{TokenID: "a", BestBid: d("0.47"), BestAsk: d("0.55"), At: start.Add(2 * time.Second)})
		f.r.Flush(ctx)

		_, batches = f.repo.last()
		assert.Equal(t, 2, batches)
	})
}

func TestRun(t *testing.T) {
	t.Parallel()

	f := newFixture(t, on(10), 0)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() {
		defer close(done)
		f.r.Run(ctx)
	}()

	// A token newly in use is recorded at once, not at the next minute.
	f.r.Used("a")

	require.Eventually(t, func() bool { return slices.Equal(tokens("a"), f.hub.watching()) }, waitFor, time.Millisecond)

	subs := f.hub.open()
	require.Len(t, subs, 1)
	subs[0].updates <- domain.QuoteUpdate{TokenID: "a", BestBid: d("0.45"), BestAsk: d("0.55"), At: start}

	require.Eventually(t, func() bool {
		f.r.mu.Lock()
		defer f.r.mu.Unlock()

		return f.r.quotes["a"].seen
	}, waitFor, time.Millisecond)

	// Stopping, it closes its subscriptions and writes what changed.
	cancel()
	<-done

	assert.Empty(t, f.hub.watching())

	saved, _ := f.repo.last()
	assert.Equal(t, "0.45", saved["a"].Bid.Price.String())
}

func TestSweep(t *testing.T) {
	t.Parallel()

	f := newFixture(t, on(10), 0)
	f.r.Sweep(context.Background())

	f.repo.mu.Lock()
	defer f.repo.mu.Unlock()

	assert.Equal(t, start.Add(-90*24*time.Hour), f.repo.before)
}

// A quote that holds is written again every hour, as now's: a backtest tells a quiet market
// by it from a gap in recording.
func TestQuietQuotesRewrittenHourly(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	f := newFixture(t, on(10), 0)
	f.r.Used("a")
	f.r.Reconcile(ctx)

	f.r.apply(domain.QuoteUpdate{TokenID: "a", BestBid: d("0.4"), BestAsk: d("0.6"), At: start.Add(time.Second)})
	f.r.Flush(ctx)

	_, batches := f.repo.last()
	require.Equal(t, 1, batches)

	// Quiet for 59 minutes: nothing more.
	for range 59 {
		f.clock.add(time.Minute)
		f.r.Flush(ctx)
	}

	_, batches = f.repo.last()
	assert.Equal(t, 1, batches, "within the hour, a quote that held is not written again")

	f.clock.add(time.Minute)
	f.r.Flush(ctx)

	saved, batches := f.repo.last()
	require.Equal(t, 2, batches, "an hour on, it is")
	assert.Equal(t, f.clock.now().UTC(), saved["a"].At, "as now's, saying it still held")
	assert.Equal(t, "0.4", saved["a"].Bid.Price.String())

	// A change after it is written at once, as ever; the hour counts from that write.
	f.clock.add(10 * time.Minute)
	f.r.apply(domain.QuoteUpdate{TokenID: "a", BestBid: d("0.41"), BestAsk: d("0.6"), At: f.clock.now()})
	f.r.Flush(ctx)

	_, batches = f.repo.last()
	require.Equal(t, 3, batches)

	f.clock.add(59 * time.Minute)
	f.r.Flush(ctx)

	_, batches = f.repo.last()
	assert.Equal(t, 3, batches)
}
