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
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/testruns"
)

// What a backtest's nodes read, as of its clock. Polymarket's data is as it is now: what was
// not known then is hidden, and what cannot be made true to then is flagged or refused.

var (
	_ ports.MarketReader       = (*past)(nil)
	_ ports.EventReader        = (*past)(nil)
	_ ports.OrderBookReader    = (*past)(nil)
	_ ports.PriceHistoryReader = (*past)(nil)
	_ ports.TradeReader        = (*past)(nil)
	_ ports.PortfolioReader    = (*past)(nil)
	_ ports.PositionReader     = (*past)(nil)
)

// quoteFresh is how long a recorded quote counts: the recorder writes a token's quote at
// least hourly while it records it, so one older than this means it was not recording.
const quoteFresh = 65 * time.Minute

// past reads as of one backtest's clock.
type past struct{ s *sim }

// notStarted is a market or event a backtest's time came before.
func notStarted(what string, at time.Time) error {
	return fmt.Errorf("%w: %s had not started by %s", domain.ErrNotFound, what, at.UTC().Format(time.RFC3339))
}

// begins is when a market began, as far as Polymarket says: its start, or else when it was
// listed. Zero when it says neither.
func begins(m domain.Market) time.Time {
	if !m.StartsAt.IsZero() {
		return m.StartsAt
	}

	return m.CreatedAt
}

func startedBy(m domain.Market, t time.Time) bool {
	b := begins(m)

	return b.IsZero() || !b.After(t)
}

func closedBy(m domain.Market, t time.Time) bool {
	return !m.ClosedAt.IsZero() && !m.ClosedAt.After(t)
}

// asOf is a market as it was at the clock: open, with its outcomes at their prices then,
// until it actually closed; after, as it is now, its result known. False for one that had
// not started.
func (p *past) asOf(ctx context.Context, m domain.Market) (domain.Market, bool, error) {
	t := p.s.clock.Now()
	p.s.remember(m)

	switch {
	case !startedBy(m, t):
		return domain.Market{}, false, nil
	case closedBy(m, t):
		return m, true, nil
	}

	m.Status, m.AcceptingOrders, m.ClosedAt = domain.MarketOpen, true, time.Time{}
	m.Outcomes = slices.Clone(m.Outcomes)

	for i, o := range m.Outcomes {
		m.Outcomes[i].Price = decimal.Zero

		if o.TokenID == "" {
			continue
		}

		pt, ok, err := p.s.d.deps.Prices.At(ctx, o.TokenID, p.s.grain, t)
		if err != nil {
			return domain.Market{}, false, err
		}

		if ok {
			m.Outcomes[i].Price = pt.Price
		}
	}

	return m, true, nil
}

func (p *past) GetMarket(ctx context.Context, id domain.MarketID) (domain.Market, error) {
	m, err := p.s.market(ctx, id)
	if err != nil {
		return domain.Market{}, err
	}

	return p.one(ctx, m)
}

func (p *past) GetMarketBySlug(ctx context.Context, slug string) (domain.Market, error) {
	m, err := p.s.d.deps.Markets.GetMarketBySlug(ctx, slug)
	if err != nil {
		return domain.Market{}, err
	}

	return p.one(ctx, m)
}

func (p *past) one(ctx context.Context, m domain.Market) (domain.Market, error) {
	got, ok, err := p.asOf(ctx, m)

	switch {
	case err != nil:
		return domain.Market{}, err
	case !ok:
		return domain.Market{}, notStarted("the market", p.s.clock.Now())
	}

	p.liquidity(ctx)

	return got, nil
}

// liquidity flags that what Polymarket says of a market's volume and liquidity is as it is
// now: a backtest cannot tell what it was then.
func (p *past) liquidity(ctx context.Context) {
	p.s.flag(ctx, domain.FlagLookahead, "Markets' volume and liquidity are as they are now, not as they were then.")
}

// Lists page through two lists: the markets open now, then those closed now that may
// still have been open at the clock. A cursor says which, and where in it.
const (
	phaseOpen   = "o:"
	phaseClosed = "c:"
)

// phased is a cursor's list and its cursor in it.
func phased(cursor string) (string, string) {
	switch {
	case strings.HasPrefix(cursor, phaseClosed):
		return phaseClosed, strings.TrimPrefix(cursor, phaseClosed)
	case strings.HasPrefix(cursor, phaseOpen):
		return phaseOpen, strings.TrimPrefix(cursor, phaseOpen)
	default:
		return phaseOpen, cursor
	}
}

func (p *past) ListMarkets(ctx context.Context, f ports.MarketFilter) (ports.Page[domain.Market], error) {
	t := p.s.clock.Now()

	if f.MinLiquidity.IsPositive() || f.MaxLiquidity.IsPositive() || f.MinVolume.IsPositive() || f.MaxVolume.IsPositive() {
		p.s.flag(ctx, domain.FlagLookahead, "Markets were picked by their volume or liquidity as they are now, not as they were then.")
	}

	wantClosed := f.Closed != nil && *f.Closed

	if len(f.MarketIDs) > 0 || len(f.Slugs) > 0 || len(f.TokenIDs) > 0 {
		return p.marketsByID(ctx, f, wantClosed)
	}

	g := f
	if g.StartsBefore.IsZero() || g.StartsBefore.After(t) {
		g.StartsBefore = t
	}

	phase, cursor := phased(f.Cursor)
	if wantClosed {
		phase = phaseClosed
	}

	no, yes := false, true

	switch phase {
	case phaseOpen:
		g.Closed = &no
	default:
		g.Closed = &yes

		// Open then and closed now: ended after then, as a market closes at its end or
		// before.
		if !wantClosed && (g.EndsAfter.IsZero() || g.EndsAfter.Before(t)) {
			g.EndsAfter = t
		}
	}

	g.Cursor = cursor

	page, err := p.s.d.deps.Markets.ListMarkets(ctx, g)
	if err != nil {
		return ports.Page[domain.Market]{}, err
	}

	out := ports.Page[domain.Market]{Items: []domain.Market{}}

	for _, m := range page.Items {
		got, ok, err := p.asOf(ctx, m)
		if err != nil {
			return ports.Page[domain.Market]{}, err
		}

		// Closed now, it is in the list asked for only as it stood then.
		if !ok || (phase == phaseClosed && closedBy(m, t) != wantClosed) {
			continue
		}

		out.Items = append(out.Items, got)
	}

	switch {
	case page.NextCursor != "":
		out.NextCursor = phase + page.NextCursor
	case phase == phaseOpen && !wantClosed:
		out.NextCursor = phaseClosed
	}

	if len(out.Items) > 0 {
		p.liquidity(ctx)
	}

	return out, nil
}

// marketsByID are the markets a list names, by ID, slug or token, as they were at the
// clock: open ones and closed ones alike, as named ones may be either now.
func (p *past) marketsByID(ctx context.Context, f ports.MarketFilter, wantClosed bool) (ports.Page[domain.Market], error) {
	t := p.s.clock.Now()
	out := ports.Page[domain.Market]{Items: []domain.Market{}}
	no, yes := false, true

	for _, closed := range []*bool{&no, &yes} {
		g := f
		g.Closed, g.Cursor = closed, ""

		page, err := p.s.d.deps.Markets.ListMarkets(ctx, g)
		if err != nil {
			return ports.Page[domain.Market]{}, err
		}

		for _, m := range page.Items {
			got, ok, err := p.asOf(ctx, m)
			if err != nil {
				return ports.Page[domain.Market]{}, err
			}

			if ok && closedBy(m, t) == wantClosed && !slices.ContainsFunc(out.Items, func(have domain.Market) bool { return have.ID == m.ID }) {
				out.Items = append(out.Items, got)
			}
		}
	}

	if f.Limit > 0 && len(out.Items) > f.Limit {
		out.Items = out.Items[:f.Limit]
	}

	if len(out.Items) > 0 {
		p.liquidity(ctx)
	}

	return out, nil
}

// eventAsOf is an event as it was at the clock: its markets as they were, those not yet
// started left out. False for one with none started, or that had not started itself.
func (p *past) eventAsOf(ctx context.Context, e domain.Event) (domain.Event, bool, error) {
	t := p.s.clock.Now()
	if !e.StartsAt.IsZero() && e.StartsAt.After(t) {
		return domain.Event{}, false, nil
	}

	markets := make([]domain.Market, 0, len(e.Markets))

	for _, m := range e.Markets {
		got, ok, err := p.asOf(ctx, m)
		if err != nil {
			return domain.Event{}, false, err
		}

		if ok {
			markets = append(markets, got)
		}
	}

	if len(markets) == 0 && len(e.Markets) > 0 {
		return domain.Event{}, false, nil
	}

	e.Markets = markets

	return e, true, nil
}

func (p *past) GetEvent(ctx context.Context, id domain.EventID) (domain.Event, error) {
	e, err := p.s.d.deps.Events.GetEvent(ctx, id)
	if err != nil {
		return domain.Event{}, err
	}

	return p.event(ctx, e)
}

func (p *past) GetEventBySlug(ctx context.Context, slug string) (domain.Event, error) {
	e, err := p.s.d.deps.Events.GetEventBySlug(ctx, slug)
	if err != nil {
		return domain.Event{}, err
	}

	return p.event(ctx, e)
}

func (p *past) event(ctx context.Context, e domain.Event) (domain.Event, error) {
	got, ok, err := p.eventAsOf(ctx, e)

	switch {
	case err != nil:
		return domain.Event{}, err
	case !ok:
		return domain.Event{}, notStarted("the event", p.s.clock.Now())
	}

	p.liquidity(ctx)

	return got, nil
}

func (p *past) ListEvents(ctx context.Context, f ports.EventFilter) (ports.Page[domain.Event], error) {
	t := p.s.clock.Now()

	if f.Featured != nil {
		p.s.flag(ctx, domain.FlagLookahead, "Events were picked by whether Polymarket features them now, not then.")
	}

	wantClosed := f.Closed != nil && *f.Closed

	phase, cursor := phased(f.Cursor)
	if wantClosed {
		phase = phaseClosed
	}

	g := f
	g.Cursor = cursor
	no, yes := false, true

	if phase == phaseOpen {
		g.Closed = &no
	} else {
		g.Closed = &yes
	}

	page, err := p.s.d.deps.Events.ListEvents(ctx, g)
	if err != nil {
		return ports.Page[domain.Event]{}, err
	}

	out := ports.Page[domain.Event]{Items: []domain.Event{}}

	for _, e := range page.Items {
		got, ok, err := p.eventAsOf(ctx, e)
		if err != nil {
			return ports.Page[domain.Event]{}, err
		}

		if !ok {
			continue
		}

		// Closed now: in the list asked for only as its markets stood then.
		if phase == phaseClosed {
			open := slices.ContainsFunc(got.Markets, func(m domain.Market) bool { return !closedBy(m, t) })
			if open == wantClosed {
				continue
			}
		}

		out.Items = append(out.Items, got)
	}

	switch {
	case page.NextCursor != "":
		out.NextCursor = phase + page.NextCursor
	case phase == phaseOpen && !wantClosed:
		out.NextCursor = phaseClosed
	}

	if len(out.Items) > 0 {
		p.liquidity(ctx)
	}

	return out, nil
}

// OrderBooks are books as they were at the clock: the best bid and ask Polythought recorded
// then, where it recorded them; else made of the historical price and the assumed spread,
// their sizes unknown, flagged.
func (p *past) OrderBooks(ctx context.Context, tokens ...domain.TokenID) ([]domain.OrderBook, error) {
	t := p.s.clock.Now()
	out := make([]domain.OrderBook, 0, len(tokens))

	for _, token := range tokens {
		if q, ok, err := p.s.quote(ctx, token, t); err != nil {
			return nil, err
		} else if ok {
			out = append(out, bookOf(q, p.s.tokenMarket(token)))
			continue
		}

		pt, ok, err := p.s.d.deps.Prices.At(ctx, token, p.s.grain, t)
		if err != nil {
			return nil, err
		}

		if !ok {
			continue // as for a token with no book
		}

		tick := p.s.tick(ctx, token)
		bid, ask := spreadAround(pt.Price, p.s.set.Spread, tick)

		book := domain.OrderBook{MarketID: p.s.tokenMarket(token), TokenID: token, TickSize: tick, At: t}
		if bid.IsPositive() {
			book.Bids = []domain.Level{{Price: bid}}
		}

		if ask.IsPositive() {
			book.Asks = []domain.Level{{Price: ask}}
		}

		out = append(out, book)

		p.s.flag(ctx, domain.FlagAssumedBook, fmt.Sprintf("A book with nothing recorded was made of the historical "+
			"price and the assumed spread of %s¢, its sizes unknown.", cents(p.s.set.Spread)))
	}

	return out, nil
}

// bookOf is a recorded quote as a book: its best bid and ask, with the shares at them where
// the market said.
func bookOf(q domain.Quote, market domain.MarketID) domain.OrderBook {
	b := domain.OrderBook{MarketID: market, TokenID: q.TokenID, At: q.At}

	if q.Bid.Price.IsPositive() {
		b.Bids = []domain.Level{q.Bid}
	}

	if q.Ask.Price.IsPositive() {
		b.Asks = []domain.Level{q.Ask}
	}

	return b
}

// spreadAround is a bid and an ask the assumed spread either side of a price, on the tick:
// the bid rounded down to it and the ask up, both kept inside 0 and 1. Zero for a side that
// would not be.
func spreadAround(price, spread, tick decimal.Decimal) (bid, ask decimal.Decimal) {
	if !tick.IsPositive() {
		tick = hundredth
	}

	bid = floorTo(price.Sub(spread), tick)
	ask = ceilTo(price.Add(spread), tick)

	if bid.LessThan(tick) {
		bid = decimal.Zero
	}

	if ask.GreaterThan(one.Sub(tick)) {
		ask = decimal.Zero
	}

	return bid, ask
}

var (
	one       = decimal.NewFromInt(1)
	hundredth = decimal.RequireFromString("0.01")
)

func floorTo(v, tick decimal.Decimal) decimal.Decimal {
	return v.Div(tick).Floor().Mul(tick)
}

func ceilTo(v, tick decimal.Decimal) decimal.Decimal {
	return v.Div(tick).Ceil().Mul(tick)
}

// cents is a dollar amount in cents, as text.
func cents(d decimal.Decimal) string {
	return d.Mul(decimal.NewFromInt(100)).String()
}

// PriceHistory is a token's history as known at the clock: each point once its bucket
// ended, at the time Polymarket stamped it, and without the settlement point a resolved
// market's history ends with. A point's bucket is its own, where Polymarket says; else the
// one asked for; else the backtest's grain.
func (p *past) PriceHistory(ctx context.Context, f ports.PriceHistoryFilter) (ports.Page[domain.PricePoint], error) {
	t := p.s.clock.Now()
	end := t.Add(time.Second) // Until is exclusive

	if f.Since.After(t) {
		return ports.Page[domain.PricePoint]{Items: []domain.PricePoint{}}, nil
	}

	if f.Until.IsZero() || f.Until.After(end) {
		f.Until = end
	}

	page, err := p.s.d.deps.History.PriceHistory(ctx, f)
	if err != nil {
		return ports.Page[domain.PricePoint]{}, err
	}

	bucket := cmp.Or(f.Bucket, p.s.grain)

	page.Items = slices.DeleteFunc(slices.Clone(page.Items), func(pt domain.PricePoint) bool {
		return pt.Settlement || pt.At.Add(cmp.Or(pt.Bucket, bucket)).After(t)
	})

	return page, nil
}

// Trades are trades up to the clock.
func (p *past) Trades(ctx context.Context, f ports.TradeFilter) (ports.Page[domain.Trade], error) {
	t := p.s.clock.Now()

	if f.Since.After(t) {
		return ports.Page[domain.Trade]{Items: []domain.Trade{}}, nil
	}

	if f.Until.IsZero() || f.Until.After(t) {
		f.Until = t
	}

	page, err := p.s.d.deps.Trades.Trades(ctx, f)
	if err != nil {
		return ports.Page[domain.Trade]{}, err
	}

	page.Items = slices.DeleteFunc(slices.Clone(page.Items), func(tr domain.Trade) bool { return tr.At.After(t) })

	return page, nil
}

// PortfolioValue is what a trader's portfolio is worth now, read once and held for the
// whole backtest: what it was worth then is not known. Flagged.
func (p *past) PortfolioValue(ctx context.Context, wallet domain.WalletAddress) (decimal.Decimal, error) {
	worth, err := p.s.worth(ctx, wallet)
	if err != nil {
		return decimal.Zero, err
	}

	p.s.flag(ctx, domain.FlagCopySizing, fmt.Sprintf("%s's portfolio was taken at what it is worth now, $%s, for the "+
		"whole backtest: what it was worth then is not known.", wallet, worth.StringFixed(2)))

	return worth, nil
}

// Positions are a trader's positions as they were at the clock, rebuilt from their trades
// up to then: the shares of each outcome, what they cost on average, and their value at
// the last price known. Flagged: transfers, splits, merges and redemptions do not show in
// trades, nor trades further back than a backtest reads. A position sold out is not there,
// as the Data API leaves it out; the rest come the costliest first.
func (p *past) Positions(ctx context.Context, f ports.PositionFilter) (ports.Page[domain.Position], error) {
	t := p.s.clock.Now()

	h, err := p.s.holdingsAt(ctx, f.Wallet, t)
	if err != nil {
		return ports.Page[domain.Position]{}, fmt.Errorf("%s's past trades: %w", f.Wallet, err)
	}

	out := []domain.Position{}
	oversold := false

	for token, x := range h.tokens {
		if len(f.MarketIDs) > 0 && !slices.Contains(f.MarketIDs, x.market) {
			continue
		}

		oversold = oversold || x.oversold

		if !x.shares.IsPositive() {
			continue
		}

		out = append(out, domain.Position{
			Wallet: f.Wallet, MarketID: x.market, TokenID: token, Title: x.title, Outcome: x.outcome, Size: x.shares,
			AvgPrice: x.cost.DivRound(x.shares, 6), RealizedPnL: x.realized.Round(6),
		})
	}

	slices.SortFunc(out, func(a, b domain.Position) int {
		return cmp.Or(b.Size.Mul(b.AvgPrice).Cmp(a.Size.Mul(a.AvgPrice)), strings.Compare(string(a.TokenID), string(b.TokenID)))
	})

	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}

	for i, pos := range out {
		pt, ok, err := p.s.d.deps.Prices.At(ctx, pos.TokenID, p.s.grain, t)
		if err != nil {
			return ports.Page[domain.Position]{}, err
		}

		if ok {
			out[i].CurrentPrice, out[i].Value = pt.Price, pos.Size.Mul(pt.Price)
			out[i].UnrealizedPnL = out[i].Value.Sub(pos.Size.Mul(pos.AvgPrice))
		}
	}

	p.s.flag(ctx, domain.FlagReconstructed, rebuiltText(f.Wallet, h, oversold))

	return ports.Page[domain.Position]{Items: out}, nil
}

// rebuiltText says what a trader's rebuilt positions miss.
func rebuiltText(wallet domain.WalletAddress, h *holdings, oversold bool) string {
	text := fmt.Sprintf("%s's positions were rebuilt from their trades up to then. Transfers, splits, merges and "+
		"redemptions do not show in trades.", wallet)

	if !h.complete {
		text += fmt.Sprintf(" Nor do their trades before %s: a backtest reads at most %d of a trader's fills before "+
			"its period.", h.since.UTC().Format(time.RFC3339), maxHeldPages*traderPage)
	}

	if oversold {
		text += " They sold more of some outcome than their trades show them buying: what they held of it came from " +
			"somewhere trades do not show."
	}

	return text
}

// rebuilt is a trader's holdings as of the clock, and how far their trades are gone through.
type rebuilt struct {
	h    *holdings
	upto time.Time // their trades before it are in h
}

// holdingsAt is what a trader held at t, rebuilt from their trades: those before the
// period read once and shared, then the period's as the clock comes to them. The clock
// never goes back.
func (s *sim) holdingsAt(ctx context.Context, wallet domain.WalletAddress, t time.Time) (*holdings, error) {
	if s.d.deps.Traders == nil {
		return nil, fmt.Errorf("%w: a wallet's positions", testruns.ErrNotInBacktest)
	}

	s.rebuiltMu.Lock()
	defer s.rebuiltMu.Unlock()

	key := strings.ToLower(string(wallet))
	r := s.rebuilt[key]

	if r == nil {
		before, err := s.d.deps.Traders.Before(ctx, wallet, s.b.From)
		if err != nil {
			return nil, err
		}

		r = &rebuilt{h: before.clone(), upto: s.b.From}
		s.rebuilt[key] = r
	}

	if !t.Before(r.upto) {
		fills, err := s.fillsBetween(ctx, wallet, r.upto, t)
		if err != nil {
			return nil, err
		}

		for _, f := range fills {
			r.h.apply(f)
		}

		r.upto = t.Add(time.Nanosecond)
	}

	return r.h.clone(), nil
}

// fillsBetween are a wallet's fills from since to until, both included, the oldest first.
// Each day is read once in the backtest, even one too recent to be shared yet.
func (s *sim) fillsBetween(ctx context.Context, wallet domain.WalletAddress, since, until time.Time) ([]domain.Trade, error) {
	var out []domain.Trade

	for d := since.UTC().Truncate(day); !d.After(until); d = d.Add(day) {
		key := traderDay{wallet: strings.ToLower(string(wallet)), day: d.Unix() / int64(day/time.Second)}

		s.mu.Lock()
		fills, ok := s.traderDays[key]
		s.mu.Unlock()

		if !ok {
			var err error
			if fills, err = s.d.deps.Traders.Day(ctx, wallet, d); err != nil {
				return nil, err
			}

			s.mu.Lock()
			s.traderDays[key] = fills
			s.mu.Unlock()
		}

		for _, f := range fills {
			if !f.At.Before(since) && !f.At.After(until) {
				out = append(out, f)
			}
		}
	}

	return out, nil
}

// datasetsPast reads datasets' rows as they were at the clock: those recorded before it.
// A dataset replaced whole since then is read as it is now, flagged: its rows before were
// dropped as it was replaced.
type datasetsPast struct{ s *sim }

func (d datasetsPast) replaced(ctx context.Context, set domain.Dataset) bool {
	if set.ReplacedAt.IsZero() || !set.ReplacedAt.After(d.s.clock.Now()) {
		return false
	}

	d.s.flag(ctx, domain.FlagLookahead, fmt.Sprintf("Dataset %q was replaced whole since, at %s: it was read as it is "+
		"now.", set.Name, set.ReplacedAt.UTC().Format(time.RFC3339)))

	return true
}

func (d datasetsPast) Latest(ctx context.Context, set domain.Dataset, key string) (domain.DatasetRow, error) {
	if d.replaced(ctx, set) {
		return d.s.d.deps.Datasets.Latest(ctx, set.ID, key)
	}

	return d.s.d.deps.Datasets.LatestBefore(ctx, set.ID, key, d.s.clock.Now())
}

func (d datasetsPast) Newest(ctx context.Context, set domain.Dataset, n int) ([]domain.DatasetRow, error) {
	if d.replaced(ctx, set) {
		return d.s.d.deps.Datasets.Newest(ctx, set.ID, n)
	}

	return d.s.d.deps.Datasets.NewestBefore(ctx, set.ID, n, d.s.clock.Now())
}
