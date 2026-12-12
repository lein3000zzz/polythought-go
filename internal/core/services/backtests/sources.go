package backtests

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
	"github.com/lein3000zzz/polythought-go/internal/core/services/traders"
)

// Where Market activity and Wallet activity get their events in a backtest: the past, read
// a day at a time as the clock comes to it. Each event goes to the workflow only once it
// was known: a trade at its time, a price once its bucket ended, a market's result at its
// close.

// source is where one of a workflow's triggers gets its events in a backtest.
type source interface {
	// next is when the trigger next starts a run; zero for never.
	next(ctx context.Context) (time.Time, error)
	// take is what the trigger emits in the run next says, and moves on past it.
	take(ctx context.Context) (engine.Ports, error)
}

// sourceChunk is how much of the past a source reads at once.
const sourceChunk = day

// event is what a trigger emits of something that happened, and when it was known.
type event struct {
	at   time.Time
	item engine.Item
}

// chunkAfter is the stretch of the period a source reads next, from loaded on; false once
// it read it all.
func (s *sim) chunkAfter(loaded time.Time) (time.Time, time.Time, bool) {
	if loaded.IsZero() {
		loaded = s.b.From
	}

	if !loaded.Before(s.b.To) {
		return loaded, loaded, false
	}

	end := loaded.Add(sourceChunk)
	if end.After(s.b.To) {
		end = s.b.To
	}

	return loaded, end, true
}

// What Polymarket does to a market's tick: it is 0.001 once the book's price goes over
// 0.96 or under 0.04.
var (
	tickHigh = decimal.RequireFromString("0.96")
	tickLow  = decimal.RequireFromString("0.04")
	fineTick = decimal.RequireFromString("0.001")
)

func pastTheLimits(price decimal.Decimal) bool {
	return price.GreaterThan(tickHigh) || price.LessThan(tickLow)
}

// marketSource is a Market activity trigger's past: trades from the trade archive, quotes
// and ticks from the price history at the backtest's grain, books from recorded quotes or
// else the price history, and results at the markets' actual close. Events within one
// batch window start one run at its end, as live, the windows counted from the period's
// start.
type marketSource struct {
	s      *sim
	node   domain.NodeID
	name   string
	tokens []domain.TokenID
	on     map[string]bool
	batch  time.Duration

	ready   bool
	markets []domain.Market                    // the tokens' markets, each once
	market  map[domain.TokenID]domain.MarketID // each token's
	last    map[domain.TokenID]*lastSeen

	loaded time.Time // what came before is read
	buf    []event   // read and not emitted yet, in time order
}

// lastSeen is what a token was last, for telling when its quote, tick or book changed.
type lastSeen struct {
	price    decimal.Decimal
	priced   bool
	fine     bool         // its tick is 0.001
	recorded domain.Quote // its last recorded quote; zero for none
	bid, ask decimal.Decimal
	booked   bool
}

// fresh says its last recorded quote still held at t.
func (st *lastSeen) fresh(t time.Time) bool {
	return !st.recorded.At.IsZero() && !st.recorded.At.After(t) && t.Sub(st.recorded.At) <= quoteFresh
}

func (m *marketSource) next(ctx context.Context) (time.Time, error) {
	for {
		if len(m.buf) > 0 {
			// A window's run waits until all of it is read.
			if w := m.windowEnd(m.buf[0].at); !m.loaded.Before(w) || !m.loaded.Before(m.s.b.To) {
				return w, nil
			}
		}

		from, to, more := m.s.chunkAfter(m.loaded)
		if !more {
			return time.Time{}, nil
		}

		if err := m.load(ctx, from, to); err != nil {
			return time.Time{}, err
		}

		m.loaded = to
	}
}

// windowEnd is when the batch window an event at t falls in ends, and its run starts.
func (m *marketSource) windowEnd(t time.Time) time.Time {
	n := t.Sub(m.s.b.From) / m.batch

	return m.s.b.From.Add((n + 1) * m.batch)
}

func (m *marketSource) take(context.Context) (engine.Ports, error) {
	if len(m.buf) == 0 {
		return nil, nil
	}

	end := m.windowEnd(m.buf[0].at)
	n := slices.IndexFunc(m.buf, func(e event) bool { return !e.at.Before(end) })

	if n < 0 {
		n = len(m.buf)
	}

	window := m.buf[:n]
	m.buf = slices.Clone(m.buf[n:])

	// The newest are kept, as live.
	if over := len(window) - triggers.MaxBatchItems; over > 0 {
		window = window[over:]
	}

	items := make([]engine.Item, len(window))
	for i, e := range window {
		items[i] = e.item
	}

	return engine.Ports{engine.DefaultPort: items}, nil
}

// prepare finds the tokens' markets, and what each token was at the period's start.
func (m *marketSource) prepare(ctx context.Context) error {
	m.market, m.last = map[domain.TokenID]domain.MarketID{}, map[domain.TokenID]*lastSeen{}

	for _, token := range m.tokens {
		mk, err := m.s.marketOfToken(ctx, token)
		if err != nil {
			return fmt.Errorf("%w: Market activity %q: token %s's market: %w", domain.ErrNotBacktestable, m.name, token, err)
		}

		m.market[token] = mk.ID
		if !slices.ContainsFunc(m.markets, func(have domain.Market) bool { return have.ID == mk.ID }) {
			m.markets = append(m.markets, mk)
		}

		st := &lastSeen{}
		m.last[token] = st

		if !m.on[triggers.KindQuote] && !m.on[triggers.KindTick] && !m.on[triggers.KindBook] {
			continue
		}

		pt, ok, err := m.s.d.deps.Prices.At(ctx, token, m.s.grain, m.s.b.From)
		if err != nil {
			return err
		}

		st.price, st.priced, st.fine = pt.Price, ok, ok && pastTheLimits(pt.Price)

		// Its book at the start: its recorded quote then, while fresh; else made of the
		// price then and the assumed spread.
		q, recorded, err := m.s.quote(ctx, token, m.s.b.From)
		if err != nil {
			return err
		}

		switch {
		case recorded:
			st.recorded, st.bid, st.ask, st.booked = q, q.Bid.Price, q.Ask.Price, true
		case st.priced:
			st.bid, st.ask = spreadAround(st.price, m.s.set.Spread, m.s.tick(ctx, token))
			st.booked = true
		}
	}

	m.ready = true

	return nil
}

// load reads the events known from from to to, to not included.
func (m *marketSource) load(ctx context.Context, from, to time.Time) error {
	if !m.ready {
		if err := m.prepare(ctx); err != nil {
			return err
		}
	}

	var got []event

	if m.on[triggers.KindTrade] {
		trades, err := m.trades(ctx, from, to)
		if err != nil {
			return err
		}

		got = append(got, trades...)
	}

	if m.on[triggers.KindQuote] || m.on[triggers.KindTick] || m.on[triggers.KindBook] {
		for _, token := range m.tokens {
			prices, err := m.prices(ctx, token, from, to)
			if err != nil {
				return err
			}

			got = append(got, prices...)
		}
	}

	if m.on[triggers.KindResolution] {
		got = append(got, m.results(from, to)...)
	}

	slices.SortStableFunc(got, func(a, b event) int { return a.at.Compare(b.at) })
	m.buf = append(m.buf, got...)

	return nil
}

// trades are the trades on its tokens from from to to, from the trade archive: refused
// when the archive is off, or does not hold them.
func (m *marketSource) trades(ctx context.Context, from, to time.Time) ([]event, error) {
	var out []event

	for _, mk := range m.markets {
		trades, held, err := m.s.tradesIn(ctx, mk.ID, from, to.Add(-time.Nanosecond))
		if err != nil {
			return nil, err
		}

		if !held {
			return nil, fmt.Errorf("%w: Market activity %q fires on trades, which a backtest reads from the trade "+
				"archive, and %s: an admin turns it on under Config, Trade archive; or take trade out of its events",
				domain.ErrNotBacktestable, m.name, m.s.archiveWhy(mk.ID))
		}

		for _, t := range trades {
			if t.At.Before(from) || !t.At.Before(to) || !slices.Contains(m.tokens, t.TokenID) {
				continue
			}

			_, items := triggers.MarketItems(domain.TradeUpdate{Trade: t})
			for _, it := range items {
				out = append(out, event{at: t.At, item: it})
			}
		}
	}

	return out, nil
}

// prices are a token's quotes, ticks and books from from to to, as the price history at
// the grain had them known, and as Polythought recorded its best bid and ask.
func (m *marketSource) prices(ctx context.Context, token domain.TokenID, from, to time.Time) ([]event, error) {
	points, err := m.s.d.deps.Prices.Window(ctx, token, m.s.grain, from, to.Add(-time.Nanosecond))
	if err != nil {
		return nil, err
	}

	var recorded []domain.Quote

	if m.s.d.deps.Quotes != nil && (m.on[triggers.KindBook] || m.on[triggers.KindQuote]) {
		if recorded, err = m.s.d.deps.Quotes.Quotes(ctx, token, from, to.Add(-time.Nanosecond)); err != nil {
			return nil, err
		}

		recorded = slices.DeleteFunc(recorded, func(q domain.Quote) bool { return !q.At.After(m.s.b.From) || !q.At.Before(to) })
	}

	st := m.last[token]
	market := m.market[token]
	tick := m.s.tick(ctx, token)

	var out []event

	// The recorded quotes and the prices, in the order they came to be known; a quote
	// before a price of the same moment.
	r := 0

	for _, pt := range points {
		at := known(pt, m.s.grain)
		if !at.After(m.s.b.From) {
			continue // known by the start: where it starts from
		}

		for ; r < len(recorded) && !recorded[r].At.After(at); r++ {
			out = append(out, m.recordedBook(st, market, recorded[r])...)
		}

		out = append(out, m.priced(st, market, token, tick, pt, at)...)
	}

	for ; r < len(recorded); r++ {
		out = append(out, m.recordedBook(st, market, recorded[r])...)
	}

	return out, nil
}

// recordedBook is a book event of a recorded quote, when the book changed.
func (m *marketSource) recordedBook(st *lastSeen, market domain.MarketID, q domain.Quote) []event {
	st.recorded = q

	if !m.on[triggers.KindBook] || st.booked && st.bid.Equal(q.Bid.Price) && st.ask.Equal(q.Ask.Price) {
		return nil
	}

	st.bid, st.ask, st.booked = q.Bid.Price, q.Ask.Price, true

	_, items := triggers.MarketItems(domain.BookSnapshot{OrderBook: bookOf(q, market)})

	return eventsAt(q.At, items)
}

// priced are the events a price brings as it comes to be known: a quote when it changed, a
// tick when it went past the limits where Polymarket makes the tick finer, and a book made
// of it when nothing was recorded then and the book it makes changed.
func (m *marketSource) priced(st *lastSeen, market domain.MarketID, token domain.TokenID, tick decimal.Decimal,
	pt domain.PricePoint, at time.Time,
) []event {
	var out []event

	changed := !st.priced || !st.price.Equal(pt.Price)
	st.price, st.priced = pt.Price, true

	grain := grainText(max(pt.Bucket, m.s.grain))
	bid, ask := spreadAround(pt.Price, m.s.set.Spread, tick)
	fresh := st.fresh(at)

	if m.on[triggers.KindQuote] && changed {
		qBid, qAsk := bid, ask

		if fresh {
			qBid, qAsk = st.recorded.Bid.Price, st.recorded.Ask.Price
		} else {
			m.s.flags.add(domain.FlagAssumedBook, m.node, fmt.Sprintf("A quote with nothing recorded had its best bid "+
				"and ask made of the historical price and the assumed spread of %s¢.", cents(m.s.set.Spread)))
		}

		_, items := triggers.MarketItems(domain.QuoteUpdate{MarketID: market, TokenID: token, BestBid: qBid, BestAsk: qAsk, At: at})
		for _, it := range items {
			it.JSON["bestBid"], it.JSON["bestAsk"] = orNull(qBid), orNull(qAsk)
			it.JSON["price"], it.JSON["grain"] = pt.Price, grain
		}

		out = append(out, eventsAt(at, items)...)
	}

	if m.on[triggers.KindTick] && !st.fine && pastTheLimits(pt.Price) {
		st.fine = true

		m.s.flags.add(domain.FlagNote, m.node, "Tick events were worked out from the price history: Polymarket makes a "+
			"market's tick 0.001 once its price goes over 0.96 or under 0.04.")

		_, items := triggers.MarketItems(domain.TickSizeChange{MarketID: market, TokenID: token, TickSize: fineTick, At: at})
		for _, it := range items {
			it.JSON["price"], it.JSON["grain"] = pt.Price, grain
		}

		out = append(out, eventsAt(at, items)...)
	}

	if m.on[triggers.KindBook] && !fresh && (!st.booked || !st.bid.Equal(bid) || !st.ask.Equal(ask)) {
		st.bid, st.ask, st.booked = bid, ask, true

		m.s.flags.add(domain.FlagAssumedBook, m.node, fmt.Sprintf("A book with nothing recorded was made of the "+
			"historical price and the assumed spread of %s¢, its sizes unknown.", cents(m.s.set.Spread)))

		book := domain.OrderBook{MarketID: market, TokenID: token, TickSize: tick, At: at}
		if bid.IsPositive() {
			book.Bids = []domain.Level{{Price: bid}}
		}

		if ask.IsPositive() {
			book.Asks = []domain.Level{{Price: ask}}
		}

		_, items := triggers.MarketItems(domain.BookSnapshot{OrderBook: book})
		for _, it := range items {
			it.JSON["grain"] = grain
		}

		out = append(out, eventsAt(at, items)...)
	}

	return out
}

// results are the tokens' markets' results, at their actual close, from from to to.
func (m *marketSource) results(from, to time.Time) []event {
	var out []event

	for _, mk := range m.markets {
		if mk.ClosedAt.IsZero() || mk.ClosedAt.Before(from) || !mk.ClosedAt.Before(to) || mk.ClosedAt.Before(m.s.b.From) {
			continue
		}

		res := domain.MarketResolution{MarketID: mk.ID, At: mk.ClosedAt}

		for _, o := range mk.Outcomes {
			if o.Price.Equal(one) {
				res.WinningTokenID, res.WinningOutcome = o.TokenID, o.Label
			}
		}

		_, items := triggers.MarketItems(res)
		out = append(out, eventsAt(mk.ClosedAt, items)...)
	}

	return out
}

func eventsAt(at time.Time, items []engine.Item) []event {
	out := make([]event, len(items))
	for i, it := range items {
		out[i] = event{at: at, item: it}
	}

	return out
}

// orNull is a price, or null for a side with none.
func orNull(d decimal.Decimal) any {
	if !d.IsPositive() {
		return nil
	}

	return d
}

// grainText is a price history's step as text: 1m, 5m, 30m, 3h.
func grainText(d time.Duration) string {
	if d >= time.Hour && d%time.Hour == 0 {
		return fmt.Sprintf("%dh", d/time.Hour)
	}

	if d%time.Minute == 0 {
		return fmt.Sprintf("%dm", d/time.Minute)
	}

	return d.String()
}

// walletLag is how long after a trade live Wallet activity starts the workflow on it, about:
// a backtest starts it then too, so that a copy never fills against the very trade it
// copies.
const walletLag = 2 * time.Second

// walletSource is a Wallet activity trigger's past: the trades its traders made over the
// period, read from the Data API, their fills grouped into trades as the live trader hub
// groups them, each gone through the trigger's own filters. A trade starts its run two
// seconds after it, as live; trades of the same moment start one run together.
type walletSource struct {
	s       *sim
	node    domain.NodeID
	params  engine.Params
	wallets []domain.WalletAddress

	loaded time.Time
	buf    []walletEvent // in the order they fire
}

type walletEvent struct {
	fire  time.Time
	trade domain.TraderTrade
	item  map[string]any
}

func (w *walletSource) next(ctx context.Context) (time.Time, error) {
	for {
		// A trade not read yet came at loaded or after, and fires a lag later.
		if len(w.buf) > 0 && (w.buf[0].fire.Before(w.loaded.Add(walletLag)) || !w.loaded.Before(w.s.b.To)) {
			return w.buf[0].fire, nil
		}

		from, to, more := w.s.chunkAfter(w.loaded)
		if !more {
			return time.Time{}, nil
		}

		if err := w.load(ctx, from, to); err != nil {
			return time.Time{}, err
		}

		w.loaded = to
	}
}

func (w *walletSource) take(context.Context) (engine.Ports, error) {
	if len(w.buf) == 0 {
		return nil, nil
	}

	at := w.buf[0].fire
	n := slices.IndexFunc(w.buf, func(e walletEvent) bool { return !e.fire.Equal(at) })

	if n < 0 {
		n = len(w.buf)
	}

	items := make([]engine.Item, n)
	for i, e := range w.buf[:n] {
		items[i] = engine.Item{JSON: e.item}
	}

	w.buf = slices.Clone(w.buf[n:])

	return engine.Ports{engine.DefaultPort: items}, nil
}

// load reads the traders' trades from from to to, to not included.
func (w *walletSource) load(ctx context.Context, from, to time.Time) error {
	var got []walletEvent

	for _, wallet := range w.wallets {
		fills, err := w.s.fillsBetween(ctx, wallet, from, to.Add(-time.Nanosecond))
		if err != nil {
			return fmt.Errorf("%s's past trades: %w", wallet, err)
		}

		for _, t := range traders.Group(fills) {
			fire := t.At.Add(walletLag)
			if t.At.Before(w.s.b.From) || !fire.Before(w.s.b.To) {
				continue
			}

			if t.MarketID == "" {
				if mk, err := w.s.marketOfToken(ctx, t.TokenID); err == nil {
					t = traders.Named(t, mk)
				}
			}

			// The trigger's own filters: its traders, sides and least dollars.
			item, skip, err := triggers.WalletItem(w.params, t)
			if err != nil || skip != "" {
				continue
			}

			got = append(got, walletEvent{fire: fire, trade: t, item: item})
		}
	}

	slices.SortStableFunc(got, func(a, b walletEvent) int {
		return cmp.Or(a.fire.Compare(b.fire), a.trade.At.Compare(b.trade.At),
			strings.Compare(strings.ToLower(string(a.trade.Wallet)), strings.ToLower(string(b.trade.Wallet))),
			strings.Compare(a.trade.TxHash, b.trade.TxHash))
	})

	w.buf = append(w.buf, got...)

	return nil
}
