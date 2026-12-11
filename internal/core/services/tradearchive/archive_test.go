package tradearchive_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/tradearchive"
)

const (
	rain = domain.MarketID("0xrain")
	snow = domain.MarketID("0xsnow")
)

var start = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

const day = 24 * time.Hour

type rig struct {
	clock *clock
	feed  *fakeFeed
	repo  *fakeRepo
	a     *tradearchive.Archive

	mu       sync.Mutex
	settings tradearchive.Settings
}

func newRig(t *testing.T, page int) *rig {
	t.Helper()

	r := &rig{
		clock:    &clock{now: start},
		feed:     newFeed(page),
		settings: tradearchive.Settings{On: true, Months: 1, Cap: 1 << 40, Fills: 2},
	}
	r.repo = newRepo(r.clock.Now)
	r.a = tradearchive.New(tradearchive.Deps{
		Feed: r.feed, Repo: r.repo, Logger: logging.Noop(), Now: r.clock.Now,
		Settings: func() tradearchive.Settings {
			r.mu.Lock()
			defer r.mu.Unlock()

			return r.settings
		},
	})

	t.Cleanup(func() { _ = r.a.Close(context.Background()) })

	return r
}

func (r *rig) set(fn func(s *tradearchive.Settings)) {
	r.mu.Lock()
	defer r.mu.Unlock()

	fn(&r.settings)
}

// ask asks for the market's trades from since, waiting for the fill.
func (r *rig) ask(t *testing.T, market domain.MarketID, since, until time.Time) ports.ArchivePage {
	t.Helper()

	page, err := r.a.ArchivedTrades(context.Background(), ports.ArchiveQuery{Market: market, Since: since, Until: until, Wait: 5 * time.Second})
	require.NoError(t, err)

	return page
}

// within are the trades from since to until, both included.
func within(trades []domain.Trade, since, until time.Time) []domain.Trade {
	var out []domain.Trade

	for _, t := range trades {
		if !t.At.Before(since) && !t.At.After(until) {
			out = append(out, t)
		}
	}

	return out
}

// assertOnce checks no trade is kept twice.
func assertOnce(t *testing.T, trades []domain.Trade) {
	t.Helper()

	seen := map[string]int{}
	for _, tr := range trades {
		seen[tr.TxHash+"/"+string(tr.Wallet)]++
	}

	for k, n := range seen {
		assert.Equal(t, 1, n, "kept %d times: %s", n, k)
	}
}

func TestOff(t *testing.T) {
	r := newRig(t, 50)
	r.set(func(s *tradearchive.Settings) { s.On = false })

	_, err := r.a.ArchivedTrades(context.Background(), ports.ArchiveQuery{Market: rain, Since: start.Add(-day)})
	require.ErrorIs(t, err, domain.ErrTradeArchiveOff)
	assert.Empty(t, r.feed.callList(), "nothing read while off")
}

func TestRefusesBadAsks(t *testing.T) {
	r := newRig(t, 50)

	for name, q := range map[string]ports.ArchiveQuery{
		"no market ID":        {Market: "rain-in-nyc", Since: start.Add(-day)},
		"no since":            {Market: rain},
		"until before since":  {Market: rain, Since: start.Add(-day), Until: start.Add(-2 * day)},
		"too many":            {Market: rain, Since: start.Add(-day), Limit: tradearchive.MaxLimit + 1},
		"a cursor of no page": {Market: rain, Since: start.Add(-day), Cursor: "nope"},
	} {
		t.Run(name, func(t *testing.T) {
			if q.Cursor != "" {
				// The repository reads cursors; the fake's refuses this one.
				r.feed.add(tradesEvery(rain, start.Add(-2*day), start.Add(-time.Hour), time.Hour)...)
				r.ask(t, rain, start.Add(-day), time.Time{})
			}

			_, err := r.a.ArchivedTrades(context.Background(), q)
			require.ErrorIs(t, err, domain.ErrInvalidInput)
		})
	}
}

func TestFillsWhatIsMissing(t *testing.T) {
	r := newRig(t, 50)
	all := tradesEvery(rain, start.Add(-25*day), start.Add(-2*time.Minute), 30*time.Minute)
	r.feed.add(all...)

	since := start.Add(-10 * day)

	page := r.ask(t, rain, since, time.Time{})
	assert.True(t, page.Complete)
	assert.False(t, page.Filling)
	assert.Equal(t, since, page.Since)
	assert.Equal(t, start.Add(-tradearchive.Settle), page.Until, "a minute ago at the latest")
	assert.False(t, page.HeldFrom.After(since))
	assert.Equal(t, within(all, since, page.Until), page.Trades, "the window's trades, the oldest first")

	first := r.feed.callList()
	require.NotEmpty(t, first)
	assert.Empty(t, first[0].cursor, "from the newest trade")
	assert.True(t, first[len(first)-1].oldest.Before(since), "the last page reaches past since")

	for _, c := range first[:len(first)-1] {
		assert.False(t, c.oldest.Before(since), "no page read past the one reaching since")
	}

	t.Run("then only the newer trades", func(t *testing.T) {
		newer := tradesEvery(rain, start.Add(30*time.Minute), start.Add(2*time.Hour), 30*time.Minute)
		r.feed.add(newer...)
		r.clock.add(2*time.Hour + time.Minute)

		before := len(r.feed.callList())
		page := r.ask(t, rain, since, time.Time{})

		calls := r.feed.callList()[before:]
		require.Len(t, calls, 1, "one page from the newest trade reaches what is held")
		assert.Empty(t, calls[0].cursor)

		assert.True(t, page.Complete)
		assert.Equal(t, within(append(all, newer...), since, page.Until), page.Trades)
	})

	t.Run("then only the older ones, on from where the last fill stopped", func(t *testing.T) {
		before := len(r.feed.callList())
		from, to := start.Add(-20*day), start.Add(-15*day)

		page := r.ask(t, rain, from, to)
		assert.True(t, page.Complete)
		assert.Equal(t, within(all, from, to), page.Trades)

		calls := r.feed.callList()[before:]
		require.NotEmpty(t, calls)

		for _, c := range calls {
			assert.NotEmpty(t, c.cursor, "never from the newest trade again")
		}

		// Some 5 days at 48 a day, 50 a page, with what lay between: no page of the 10
		// days held is read again.
		assert.LessOrEqual(t, len(calls), 11)
	})

	t.Run("each trade kept once, in one span", func(t *testing.T) {
		assertOnce(t, r.repo.held(rain))

		spans, err := r.repo.Spans(context.Background(), rain)
		require.NoError(t, err)
		require.Len(t, spans, 1)
	})
}

func TestFillsAGapFromItsCursor(t *testing.T) {
	r := newRig(t, 50)
	old := tradesEvery(rain, start.Add(-10*day), start.Add(-2*time.Minute), 30*time.Minute)
	r.feed.add(old...)

	page := r.ask(t, rain, start.Add(-5*day), time.Time{})
	require.True(t, page.Complete)

	// Three days on, the fill of the newer trades fails on its third page.
	newer := tradesEvery(rain, start.Add(30*time.Minute), start.Add(3*day), 30*time.Minute)
	r.feed.add(newer...)
	r.clock.add(3*day + 2*time.Minute)

	before := len(r.feed.callList())
	r.feed.set(func(f *fakeFeed) { f.failAt = before + 3 })

	page = r.ask(t, rain, start.Add(-5*day), time.Time{})
	assert.False(t, page.Complete)
	assert.Contains(t, page.Failed, "polymarket down")
	assert.False(t, page.HeldFrom.IsZero(), "the newest trades are held, from where the fill got to")

	spans, err := r.repo.Spans(context.Background(), rain)
	require.NoError(t, err)
	require.Len(t, spans, 2, "what the fill got, and a gap below it")

	// The next fill goes on from the newer span's cursor, through the gap, into the older.
	r.feed.set(func(f *fakeFeed) { f.failAt = 0 })
	before = len(r.feed.callList())

	page = r.ask(t, rain, start.Add(-5*day), time.Time{})
	assert.True(t, page.Complete)
	assert.Empty(t, page.Failed)

	all := append(old, newer...)
	assert.Equal(t, within(all, page.Since, page.Until), page.Trades)

	calls := r.feed.callList()[before:]
	require.NotEmpty(t, calls)
	assert.NotEmpty(t, calls[0].cursor, "on from the cursor")
	assert.Less(t, len(calls), 4, "the gap's pages only: 3 days less the 100 trades held")

	spans, err = r.repo.Spans(context.Background(), rain)
	require.NoError(t, err)
	assert.Len(t, spans, 1)
	assertOnce(t, r.repo.held(rain))
}

func TestKeepsATransactionsTrades(t *testing.T) {
	r := newRig(t, 2)

	at := start.Add(-20 * time.Minute)
	x1, x2 := trade(rain, at, "0xx"), trade(rain, at, "0xx")
	x2.Wallet = "0x00000000000000000000000000000000000000bb"

	// Newest first: a, x1 | x2, b | c. The transaction's trades span two pages.
	r.feed.add(
		trade(rain, start.Add(-40*time.Minute), "0xc"), trade(rain, start.Add(-30*time.Minute), "0xb"),
		x2, x1, trade(rain, start.Add(-10*time.Minute), "0xa"),
	)

	page := r.ask(t, rain, start.Add(-time.Hour), time.Time{})
	require.True(t, page.Complete)
	require.Len(t, page.Trades, 5)

	// A trade more, and the fill from the newest trade reads the newest again: kept once.
	r.feed.add(trade(rain, start.Add(5*time.Minute), "0xd"))
	r.clock.add(10 * time.Minute)

	page = r.ask(t, rain, start.Add(-time.Hour), time.Time{})
	require.True(t, page.Complete)
	assert.Len(t, page.Trades, 6)
	assertOnce(t, r.repo.held(rain))
}

func TestPages(t *testing.T) {
	r := newRig(t, 50)
	all := tradesEvery(rain, start.Add(-3*day), start.Add(-2*time.Minute), 10*time.Minute)
	r.feed.add(all...)

	since := start.Add(-2 * day)
	want := within(all, since, start.Add(-tradearchive.Settle))

	var (
		got    []domain.Trade
		cursor string
	)

	for range 10 {
		page, err := r.a.ArchivedTrades(context.Background(), ports.ArchiveQuery{
			Market: rain, Since: since, Cursor: cursor, Limit: 100, Wait: 5 * time.Second,
		})
		require.NoError(t, err)
		require.True(t, page.Complete)

		got = append(got, page.Trades...)

		if cursor = page.Next; cursor == "" {
			break
		}
	}

	assert.Equal(t, want, got)
}

func TestAsksShareOneFill(t *testing.T) {
	r := newRig(t, 50)
	r.feed.add(tradesEvery(rain, start.Add(-5*day), start.Add(-2*time.Minute), 30*time.Minute)...)

	gate := make(chan struct{})
	r.feed.set(func(f *fakeFeed) { f.gate = gate })

	var wg sync.WaitGroup

	for i := range 5 {
		wg.Go(func() {
			// Each asks a little further back: the fill widens to the oldest.
			page, err := r.a.ArchivedTrades(context.Background(), ports.ArchiveQuery{Market: rain, Since: start.Add(-day - time.Duration(i)*time.Hour)})
			assert.NoError(t, err)
			assert.False(t, page.Complete, "answered at once, before the fill")
			assert.True(t, page.Filling)
		})
	}

	wg.Wait()

	st, err := r.a.Status(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, st.Running+st.Queued, "one fill for the market")

	close(gate)

	page := r.ask(t, rain, start.Add(-day-4*time.Hour), time.Time{})
	assert.True(t, page.Complete)

	heads := 0

	for _, c := range r.feed.callList() {
		if c.cursor == "" {
			heads++
		}
	}

	assert.Equal(t, 1, heads, "one walk from the newest trade")
}

func TestFillsAtOnce(t *testing.T) {
	r := newRig(t, 50)
	r.set(func(s *tradearchive.Settings) { s.Fills = 1 })
	r.feed.add(tradesEvery(rain, start.Add(-2*day), start.Add(-2*time.Minute), time.Hour)...)
	r.feed.add(tradesEvery(snow, start.Add(-2*day), start.Add(-2*time.Minute), time.Hour)...)

	gate := make(chan struct{})
	r.feed.set(func(f *fakeFeed) { f.gate = gate })

	for _, m := range []domain.MarketID{rain, snow} {
		_, err := r.a.ArchivedTrades(context.Background(), ports.ArchiveQuery{Market: m, Since: start.Add(-day)})
		require.NoError(t, err)
	}

	require.Eventually(t, func() bool {
		st, err := r.a.Status(context.Background())
		return err == nil && st.Running == 1 && st.Queued == 1
	}, 5*time.Second, 10*time.Millisecond, "one fill runs, the other waits for its turn")

	// Let more run at once: the waiting one starts.
	r.set(func(s *tradearchive.Settings) { s.Fills = 2 })
	r.a.Wake()

	require.Eventually(t, func() bool {
		st, err := r.a.Status(context.Background())
		return err == nil && st.Running == 2
	}, 5*time.Second, 10*time.Millisecond)

	close(gate)

	for _, m := range []domain.MarketID{rain, snow} {
		assert.True(t, r.ask(t, m, start.Add(-day), time.Time{}).Complete)
	}
}

func TestNeverPastTheHorizon(t *testing.T) {
	r := newRig(t, 50)
	r.feed.add(tradesEvery(rain, start.Add(-60*day), start.Add(-2*time.Minute), time.Hour)...)

	horizon := start.AddDate(0, -1, 0)

	page := r.ask(t, rain, start.Add(-60*day), time.Time{})
	assert.Equal(t, horizon, page.Since, "no further back than a month")
	assert.True(t, page.Complete)
	require.NotEmpty(t, page.Trades)
	assert.False(t, page.Trades[0].At.Before(horizon))

	for _, c := range r.feed.callList() {
		assert.False(t, c.newest.Before(horizon), "a page wholly past the horizon was read")
	}

	for _, tr := range r.repo.held(rain) {
		assert.False(t, tr.At.Before(horizon), "a trade from past the horizon was kept")
	}

	spans, err := r.repo.Spans(context.Background(), rain)
	require.NoError(t, err)
	require.Len(t, spans, 1)
	assert.Equal(t, horizon, spans[0].Since)
	assert.False(t, spans[0].First)
}

func TestHoldsAMarketFromItsFirstTrade(t *testing.T) {
	r := newRig(t, 50)
	r.feed.add(tradesEvery(rain, start.Add(-5*day), start.Add(-2*time.Minute), 6*time.Hour)...)

	page := r.ask(t, rain, start.Add(-20*day), time.Time{})
	require.True(t, page.Complete)
	assert.Len(t, page.Trades, 20)

	before := len(r.feed.callList())

	page = r.ask(t, rain, start.Add(-25*day), start.Add(-10*day))
	assert.True(t, page.Complete, "nothing before its first trade")
	assert.Empty(t, page.Trades)
	assert.Len(t, r.feed.callList(), before, "nothing read again")
}

func TestEvictsTheMarketsReadLongestAgo(t *testing.T) {
	r := newRig(t, 50)
	r.set(func(s *tradearchive.Settings) { s.Cap = 150 * r.repo.perByte })
	r.feed.add(tradesEvery(rain, start.Add(-4*day), start.Add(-2*time.Minute), time.Hour)...)
	r.feed.add(tradesEvery(snow, start.Add(-4*day), start.Add(-2*time.Minute), time.Hour)...)

	require.True(t, r.ask(t, rain, start.Add(-3*day), time.Time{}).Complete)
	r.clock.add(time.Minute)

	// Snow's trades and rain's are past the cap: rain, read longest ago, goes whole.
	require.True(t, r.ask(t, snow, start.Add(-3*day), time.Time{}).Complete)
	assert.False(t, r.repo.has(rain))
	assert.True(t, r.repo.has(snow))

	// Asked again, rain is filled again, and snow goes.
	r.clock.add(time.Minute)
	require.True(t, r.ask(t, rain, start.Add(-3*day), time.Time{}).Complete)
	assert.True(t, r.repo.has(rain))
	assert.False(t, r.repo.has(snow))

	u, err := r.repo.Usage(context.Background())
	require.NoError(t, err)
	assert.LessOrEqual(t, u.Bytes, 150*r.repo.perByte)
}

func TestStopsAtTheCapWithNothingToEvict(t *testing.T) {
	r := newRig(t, 50)
	r.set(func(s *tradearchive.Settings) { s.Cap = 30 * r.repo.perByte })
	r.feed.add(tradesEvery(rain, start.Add(-4*day), start.Add(-2*time.Minute), time.Hour)...)

	page := r.ask(t, rain, start.Add(-3*day), time.Time{})
	assert.False(t, page.Complete)
	assert.Equal(t, tradearchive.ErrFull.Error(), page.Failed)
	assert.Len(t, r.feed.callList(), 1, "it stopped at the first page past the cap")
}

func TestSweepsPastTheHorizon(t *testing.T) {
	r := newRig(t, 50)
	r.feed.add(tradesEvery(rain, start.Add(-40*day), start.Add(-2*time.Minute), time.Hour)...)

	require.True(t, r.ask(t, rain, start.Add(-29*day), time.Time{}).Complete)

	r.clock.add(5 * day)
	r.a.Sweep(context.Background())

	horizon := r.clock.Now().AddDate(0, -1, 0)

	held := r.repo.held(rain)
	require.NotEmpty(t, held)
	assert.False(t, held[0].At.Before(horizon), "the trades past the horizon went")

	spans, err := r.repo.Spans(context.Background(), rain)
	require.NoError(t, err)
	require.Len(t, spans, 1)
	assert.Equal(t, horizon, spans[0].Since)
}

func TestStartsOverWhenACursorGoesStale(t *testing.T) {
	r := newRig(t, 50)
	all := tradesEvery(rain, start.Add(-10*day), start.Add(-2*time.Minute), time.Hour)
	r.feed.add(all...)

	require.True(t, r.ask(t, rain, start.Add(-3*day), time.Time{}).Complete)

	before := len(r.feed.callList())
	r.feed.set(func(f *fakeFeed) { f.stale = true })

	// The span's cursor is refused: the fill starts from the newest trade, to go through
	// what is held on to what is not. The fake refuses every cursor, so it gives up.
	page := r.ask(t, rain, start.Add(-6*day), time.Time{})
	assert.False(t, page.Complete)
	assert.Contains(t, page.Failed, ports.ErrStaleCursor.Error())

	calls := r.feed.callList()[before:]
	require.GreaterOrEqual(t, len(calls), 2)
	assert.NotEmpty(t, calls[0].cursor, "the span's cursor first")
	assert.Empty(t, calls[1].cursor, "then from the newest trade")

	spans, err := r.repo.Spans(context.Background(), rain)
	require.NoError(t, err)
	require.NotEmpty(t, spans)

	// Taken again, the cursors work: the fill goes through to the trades wanted.
	r.feed.set(func(f *fakeFeed) { f.stale = false })

	page = r.ask(t, rain, start.Add(-6*day), time.Time{})
	assert.True(t, page.Complete)
	assert.Equal(t, within(all, page.Since, page.Until), page.Trades)
	assertOnce(t, r.repo.held(rain))
}
