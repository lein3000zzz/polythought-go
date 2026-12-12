package backtests

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/datasets"
	"github.com/lein3000zzz/polythought-go/internal/core/services/testruns"
)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

// june is a week in the past of the tests' now.
var (
	june1 = time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	now   = time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)
)

// outside records whatever reaches a real port: a backtest must leave it empty.
type outside struct {
	mu       sync.Mutex
	orders   []domain.OrderRequest
	messages []ports.UserMessage
	posts    []string
	requests []ports.HTTPRequest
	rows     [][]json.RawMessage
}

func (o *outside) add(f func()) {
	o.mu.Lock()
	defer o.mu.Unlock()
	f()
}

type realTrading struct{ o *outside }

func (t realTrading) Place(_ context.Context, req domain.OrderRequest) (domain.PlacedOrder, error) {
	t.o.add(func() { t.o.orders = append(t.o.orders, req) })
	return domain.PlacedOrder{OrderRequest: req, ID: "real", Status: domain.OrderFilled}, nil
}

func (t realTrading) PlaceBatch(_ context.Context, reqs []domain.OrderRequest) ([]ports.PlaceResult, error) {
	t.o.add(func() { t.o.orders = append(t.o.orders, reqs...) })
	return nil, nil
}

func (realTrading) CancelOrders(context.Context, ports.CancelRequest) ([]ports.CancelResult, error) {
	return nil, nil
}

func (realTrading) OrderEvents(context.Context, domain.WorkflowID) <-chan domain.OrderEvent {
	return make(chan domain.OrderEvent)
}

func (realTrading) Mode(context.Context, domain.WorkflowID) (domain.TradingMode, error) {
	return domain.ModeLive, nil
}

func (realTrading) Worth(context.Context, domain.UserID, domain.WorkflowID) (decimal.Decimal, error) {
	return d("50000"), nil
}

func (realTrading) Resting(context.Context, domain.WorkflowID) (map[domain.MarketID]decimal.Decimal, error) {
	return nil, nil
}

type realBooks struct{}

func (realBooks) Holding(context.Context, domain.HoldingKey) (domain.Holding, error) {
	return domain.Holding{Shares: d("999")}, nil
}

func (realBooks) Holdings(context.Context, domain.WorkflowID) ([]domain.Holding, error) {
	return nil, nil
}

func (realBooks) Spent(context.Context, domain.WorkflowID, domain.TradingMode, time.Time) (decimal.Decimal, error) {
	return decimal.Zero, nil
}

type realTelegram struct{ o *outside }

func (t realTelegram) MessageUser(_ context.Context, _ domain.UserID, m ports.UserMessage) error {
	t.o.add(func() { t.o.messages = append(t.o.messages, m) })
	return nil
}

func (t realTelegram) AskUser(_ context.Context, _ domain.UserID, q ports.Question) (int, error) {
	t.o.add(func() { t.o.messages = append(t.o.messages, ports.UserMessage{HTML: q.HTML}) })
	return 7, nil
}

func (realTelegram) CloseQuestion(context.Context, domain.UserID, int, string) error { return nil }

func (t realTelegram) RemindQuestion(context.Context, domain.UserID, domain.WorkflowID, int, time.Duration) error {
	t.o.add(func() { t.o.messages = append(t.o.messages, ports.UserMessage{HTML: "reminder"}) })
	return nil
}

func (realTelegram) Subscribe(domain.UserID, func(string) bool) (<-chan ports.TelegramInboxMessage, func()) {
	panic("a backtest listened on Telegram")
}

type realWebhooks struct{ o *outside }

func (w realWebhooks) Post(_ context.Context, url string, _ []byte, _ map[string]string) error {
	w.o.add(func() { w.o.posts = append(w.o.posts, url) })
	return nil
}

type realHTTP struct{ o *outside }

func (h realHTTP) Do(_ context.Context, req ports.HTTPRequest) (ports.HTTPResponse, error) {
	h.o.add(func() { h.o.requests = append(h.o.requests, req) })
	return ports.HTTPResponse{Status: 200, Body: []byte(`{"ok":true}`), Header: map[string][]string{"Content-Type": {"application/json"}}}, nil
}

type realDatasets struct{ o *outside }

func (realDatasets) Get(_ context.Context, owner domain.UserID, name string) (domain.Dataset, error) {
	return domain.Dataset{ID: "ds", OwnerID: owner, Name: name}, nil
}

func (s realDatasets) Record(_ context.Context, _ domain.Dataset, rows []json.RawMessage) (map[int]error, error) {
	s.o.add(func() { s.o.rows = append(s.o.rows, rows) })
	return nil, nil
}

func (realDatasets) Latest(context.Context, domain.Dataset, string) (domain.DatasetRow, error) {
	return domain.DatasetRow{}, domain.ErrNotFound
}

func (realDatasets) Newest(context.Context, domain.Dataset, int) ([]domain.DatasetRow, error) {
	return nil, nil
}

// models answers Ask a model: the outside, which a backtest reaches only when set to live.
type models struct{}

func (models) Ask(context.Context, domain.UserID, string, []json.RawMessage, json.RawMessage, time.Duration) (ports.ModelAnswer, error) {
	return ports.ModelAnswer{}, nil
}

// feeds are the live feeds triggers start on, which a backtest never subscribes to.
type feeds struct{}

func (feeds) Subscribe(context.Context, []domain.TokenID) (ports.FeedSubscription, error) {
	panic("a backtest subscribed to the live market")
}

func (feeds) Follow(context.Context, []domain.WalletAddress, time.Time) (ports.TraderSubscription, error) {
	panic("a backtest followed live traders")
}

func (feeds) Listen(domain.WorkflowID, domain.NodeID) (<-chan ports.HookCall, func()) {
	panic("a backtest listened for webhooks")
}

// agents are the owner's agents, always around.
type agents struct{}

func (agents) Around(domain.UserID) bool { return true }

// pastMarket is Polymarket as it is now, for the tests: one market, m1, of tokens yes and
// no, which opened on May 20, and closes and resolves to yes as closes says. Its price is
// as price says, a point every bucket; a resolved one's history ends with its settlement.
type pastMarket struct {
	mu         sync.Mutex
	starts     time.Time
	closes     time.Time // zero: still open
	price      func(token domain.TokenID, t time.Time) decimal.Decimal
	asked      []ports.PriceHistoryFilter
	trades     []domain.Trade
	worth      decimal.Decimal
	fee        decimal.Decimal
	archiveOff bool // the trade archive is off
}

func newPastMarket() *pastMarket {
	return &pastMarket{
		starts: time.Date(2026, 5, 20, 0, 0, 0, 0, time.UTC),
		price: func(token domain.TokenID, t time.Time) decimal.Decimal {
			switch token {
			case "no":
				return d("0.60")
			case "up", "down":
				return d("0.30")
			}

			return d("0.40")
		},
		worth: d("12345"),
	}
}

func (m *pastMarket) market() domain.Market {
	mk := domain.Market{
		ID: "m1", Slug: "rain", Question: "Will it rain?", Status: domain.MarketOpen, AcceptingOrders: true,
		TickSize: d("0.01"), MinOrderSize: d("1"), StartsAt: m.starts, EndsAt: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
		Liquidity: d("5000"), Volume24h: d("900"),
		Outcomes: []domain.Outcome{{TokenID: "yes", Label: "Yes", Price: d("0.99")}, {TokenID: "no", Label: "No", Price: d("0.01")}},
	}

	if !m.closes.IsZero() {
		mk.Status, mk.AcceptingOrders, mk.ClosedAt = domain.MarketResolved, false, m.closes
		mk.Outcomes[0].Price, mk.Outcomes[1].Price = d("1"), d("0")
	}

	return mk
}

// second is a second market, m2, of tokens up and down, which never closes.
func second(starts time.Time) domain.Market {
	return domain.Market{
		ID: "m2", Slug: "temp", Question: "Up or down?", Status: domain.MarketOpen, AcceptingOrders: true,
		TickSize: d("0.01"), MinOrderSize: d("1"), StartsAt: starts, EndsAt: time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
		Outcomes: []domain.Outcome{{TokenID: "up", Label: "Up", Price: d("0.5")}, {TokenID: "down", Label: "Down", Price: d("0.5")}},
	}
}

func (m *pastMarket) ListMarkets(_ context.Context, f ports.MarketFilter) (ports.Page[domain.Market], error) {
	var out []domain.Market

	for _, mk := range []domain.Market{m.market(), second(m.starts)} {
		closed := !mk.ClosedAt.IsZero()

		if f.Closed != nil && *f.Closed != closed || f.Closed == nil && closed {
			continue
		}

		if len(f.TokenIDs) > 0 && !slices.ContainsFunc(f.TokenIDs, func(t domain.TokenID) bool { return slices.Contains(mk.TokenIDs(), t) }) {
			continue
		}

		if len(f.TokenIDs) == 0 && mk.ID == "m2" {
			continue // lists show m1 alone
		}

		if !f.StartsBefore.IsZero() && mk.StartsAt.After(f.StartsBefore) {
			continue
		}

		out = append(out, mk)
	}

	return ports.Page[domain.Market]{Items: out}, nil
}

func (m *pastMarket) GetMarket(_ context.Context, id domain.MarketID) (domain.Market, error) {
	switch id {
	case "m1":
		return m.market(), nil
	case "m2":
		return second(m.starts), nil
	}

	return domain.Market{}, domain.ErrNotFound
}

func (m *pastMarket) GetMarketBySlug(ctx context.Context, _ string) (domain.Market, error) {
	return m.GetMarket(ctx, "m1")
}

func (m *pastMarket) ListEvents(context.Context, ports.EventFilter) (ports.Page[domain.Event], error) {
	return ports.Page[domain.Event]{Items: []domain.Event{{ID: "e1", Title: "Rain", Markets: []domain.Market{m.market()}}}}, nil
}

func (m *pastMarket) GetEvent(context.Context, domain.EventID) (domain.Event, error) {
	return domain.Event{ID: "e1", Title: "Rain", Markets: []domain.Market{m.market()}}, nil
}

func (m *pastMarket) GetEventBySlug(ctx context.Context, _ string) (domain.Event, error) {
	return m.GetEvent(ctx, "e1")
}

// PriceHistory serves a point every bucket from Since to Until, each stamped at its bucket's
// start and saying its bucket, and for a resolved market its settlement after them: at
// Until, whatever Until is.
func (m *pastMarket) PriceHistory(_ context.Context, f ports.PriceHistoryFilter) (ports.Page[domain.PricePoint], error) {
	m.mu.Lock()
	m.asked = append(m.asked, f)
	m.mu.Unlock()

	bucket := max(f.Bucket, time.Minute)
	end := f.Until
	if end.IsZero() {
		end = now
	}

	var out []domain.PricePoint

	for t := f.Since; t.Before(end); t = t.Add(bucket) {
		if t.Before(m.starts) {
			continue
		}

		out = append(out, domain.PricePoint{At: t, Price: m.price(f.TokenID, t), Bucket: bucket})
	}

	if !m.closes.IsZero() && (f.TokenID == "yes" || f.TokenID == "no") {
		final := d("1")
		if f.TokenID == "no" {
			final = d("0")
		}

		out = append(out, domain.PricePoint{At: end, Price: final, Settlement: true})
	}

	return ports.Page[domain.PricePoint]{Items: out}, nil
}

func (m *pastMarket) Trades(_ context.Context, f ports.TradeFilter) (ports.Page[domain.Trade], error) {
	var out []domain.Trade

	for _, t := range m.trades {
		if (f.Since.IsZero() || !t.At.Before(f.Since)) && (f.Until.IsZero() || !t.At.After(f.Until)) {
			out = append(out, t)
		}
	}

	return ports.Page[domain.Trade]{Items: out}, nil
}

// OrderBooks is the live book as it is today, which a backtest must never read: its ask is
// far from any price in the past.
func (m *pastMarket) OrderBooks(_ context.Context, tokens ...domain.TokenID) ([]domain.OrderBook, error) {
	out := make([]domain.OrderBook, len(tokens))
	for i, t := range tokens {
		out[i] = domain.OrderBook{MarketID: "m1", TokenID: t, Asks: []domain.Level{{Price: d("0.97"), Size: d("1000")}},
			Bids: []domain.Level{{Price: d("0.96"), Size: d("1000")}}}
	}

	return out, nil
}

// ArchivedTrades are the market's trades in the window, all held, unless the archive is off.
func (m *pastMarket) ArchivedTrades(_ context.Context, q ports.ArchiveQuery) (ports.ArchivePage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.archiveOff {
		return ports.ArchivePage{}, domain.ErrTradeArchiveOff
	}

	since, until := q.Since.Truncate(time.Second), q.Until.Truncate(time.Second)
	page := ports.ArchivePage{Trades: []domain.Trade{}, Since: since, Until: until, Complete: true, HeldFrom: since}

	for _, t := range m.trades {
		if t.MarketID == q.Market && !t.At.Before(since) && !t.At.After(until) {
			page.Trades = append(page.Trades, t)
		}
	}

	if q.Limit > 0 && len(page.Trades) > q.Limit {
		page.Trades = page.Trades[:q.Limit]
	}

	return page, nil
}

func (m *pastMarket) PortfolioValue(context.Context, domain.WalletAddress) (decimal.Decimal, error) {
	return m.worth, nil
}

func (m *pastMarket) TradingRules(context.Context, domain.MarketID) (domain.TradingRules, error) {
	return domain.TradingRules{MarketID: "m1", TickSize: d("0.01"), MinOrderSize: d("1"), Fees: domain.FeeSchedule{Rate: m.fee}}, nil
}

// traderAPI is Polymarket's Data API for traders' fills: a wallet's, the newest first, from
// start to end both counting to the second, a page at a time. It notes what it was asked,
// and for whom, as the client's fair queue takes turns by it.
type traderAPI struct {
	mu    sync.Mutex
	fills []domain.Trade
	page  int // the most it serves a page; 0 for 1000
	asked []ports.TradeFilter
	whose []domain.UserID
}

func (a *traderAPI) Trades(ctx context.Context, f ports.TradeFilter) (ports.Page[domain.Trade], error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.asked = append(a.asked, f)
	a.whose = append(a.whose, ports.UserOf(ctx))

	var all []domain.Trade

	for _, t := range slices.Backward(a.fills) {
		if !strings.EqualFold(string(t.Wallet), string(f.Wallet)) {
			continue
		}

		if !f.Since.IsZero() && t.At.Unix() < f.Since.Unix() || !f.Until.IsZero() && t.At.Unix() > f.Until.Unix() {
			continue
		}

		all = append(all, t)
	}

	slices.SortStableFunc(all, func(x, y domain.Trade) int { return y.At.Compare(x.At) })

	size := cmp.Or(a.page, 1000)
	if f.Limit > 0 {
		size = min(size, f.Limit)
	}

	start := 0
	if f.Cursor != "" {
		start, _ = strconv.Atoi(f.Cursor)
	}

	end := min(start+size, len(all))
	page := ports.Page[domain.Trade]{Items: slices.Clone(all[start:end])}

	if end < len(all) {
		page.NextCursor = strconv.Itoa(end)
	}

	return page, nil
}

func (a *traderAPI) calls() int {
	a.mu.Lock()
	defer a.mu.Unlock()

	return len(a.asked)
}

// fill is a trader's fill, as the Data API lists it.
func fill(wallet domain.WalletAddress, tx string, token domain.TokenID, side domain.Side, price, size string, at time.Time) domain.Trade {
	market := domain.MarketID("m1")
	if token == "up" || token == "down" {
		market = "m2"
	}

	return domain.Trade{
		Wallet: wallet, TxHash: tx, TokenID: token, MarketID: market, Side: side, Price: d(price), Size: d(size), At: at,
		Title: "Will it rain?", Outcome: "Yes", Name: "whale",
	}
}

// todaysPositions are wallets' positions as they are today, which a backtest must never
// read.
type todaysPositions struct {
	mu   sync.Mutex
	read int
}

func (p *todaysPositions) Positions(context.Context, ports.PositionFilter) (ports.Page[domain.Position], error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.read++

	return ports.Page[domain.Position]{Items: []domain.Position{{MarketID: "m1", TokenID: "yes", Size: d("999999")}}}, nil
}

// quotes are recorded quotes, by token, the oldest first.
type quotes struct {
	mu   sync.Mutex
	list map[domain.TokenID][]domain.Quote
}

func (q *quotes) SaveQuotes(_ context.Context, list []domain.Quote) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.list == nil {
		q.list = map[domain.TokenID][]domain.Quote{}
	}

	for _, x := range list {
		q.list[x.TokenID] = append(q.list[x.TokenID], x)
	}

	return nil
}

func (q *quotes) Quotes(_ context.Context, token domain.TokenID, from, to time.Time) ([]domain.Quote, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	var out []domain.Quote

	for _, x := range q.list[token] {
		if !x.At.Before(from) && !x.At.After(to) {
			out = append(out, x)
		}
	}

	return out, nil
}

func (q *quotes) QuoteAt(_ context.Context, token domain.TokenID, at time.Time) (domain.Quote, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	var found *domain.Quote

	for i, x := range q.list[token] {
		if !x.At.After(at) {
			found = &q.list[token][i]
		}
	}

	if found == nil {
		return domain.Quote{}, domain.ErrNotFound
	}

	return *found, nil
}

func (q *quotes) SweepQuotes(context.Context, time.Time) (int64, error) { return 0, nil }

// rows is a dataset's rows, for reading as they were.
type rows struct {
	list []domain.DatasetRow
}

func (r rows) Latest(_ context.Context, _ domain.DatasetID, key string) (domain.DatasetRow, error) {
	return r.LatestBefore(context.Background(), "", key, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC))
}

func (r rows) Newest(_ context.Context, _ domain.DatasetID, n int) ([]domain.DatasetRow, error) {
	return r.NewestBefore(context.Background(), "", n, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC))
}

func (r rows) LatestBefore(_ context.Context, _ domain.DatasetID, key string, before time.Time) (domain.DatasetRow, error) {
	for _, row := range slices.Backward(r.list) {
		if row.Key == key && row.At.Before(before) {
			return row, nil
		}
	}

	return domain.DatasetRow{}, domain.ErrNotFound
}

func (r rows) NewestBefore(_ context.Context, _ domain.DatasetID, n int, before time.Time) ([]domain.DatasetRow, error) {
	var out []domain.DatasetRow

	for _, row := range r.list {
		if row.At.Before(before) {
			out = append(out, row)
		}
	}

	if len(out) > n {
		out = out[len(out)-n:]
	}

	return out, nil
}

// repo keeps backtests in memory.
type repo struct {
	mu      sync.Mutex
	list    []domain.Backtest
	equity  map[domain.BacktestID][]domain.EquityPoint
	reports map[domain.BacktestID]domain.BacktestReport
	orders  map[domain.BacktestID][]domain.PlacedOrder
	saves   chan domain.Backtest // each save, when set
}

func (r *repo) OwnerBacktests(_ context.Context, owner domain.UserID, _ ports.PageFilter) (ports.Page[domain.Backtest], error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := []domain.Backtest{}

	for _, b := range slices.Backward(r.list) {
		if b.OwnerID == owner {
			out = append(out, b)
		}
	}

	return ports.Page[domain.Backtest]{Items: out}, nil
}

func (r *repo) SaveReport(_ context.Context, id domain.BacktestID, rep domain.BacktestReport, orders []domain.PlacedOrder) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.reports == nil {
		r.reports, r.orders = map[domain.BacktestID]domain.BacktestReport{}, map[domain.BacktestID][]domain.PlacedOrder{}
	}

	r.reports[id], r.orders[id] = rep, slices.Clone(orders)

	return nil
}

func (r *repo) Report(_ context.Context, id domain.BacktestID) (*domain.BacktestReport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	rep, ok := r.reports[id]
	if !ok {
		return nil, nil
	}

	return &rep, nil
}

func (r *repo) ReportOrders(_ context.Context, id domain.BacktestID) ([]domain.PlacedOrder, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.orders[id]), nil
}

func (r *repo) CreateBacktest(_ context.Context, b domain.Backtest) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.list = append(r.list, b)

	return nil
}

func (r *repo) Backtest(_ context.Context, id domain.BacktestID) (domain.Backtest, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, b := range r.list {
		if b.ID == id {
			return b, nil
		}
	}

	return domain.Backtest{}, domain.ErrNotFound
}

func (r *repo) Backtests(_ context.Context, wf domain.WorkflowID, _ ports.PageFilter) (ports.Page[domain.Backtest], error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var out []domain.Backtest

	for _, b := range slices.Backward(r.list) {
		if b.WorkflowID == wf {
			out = append(out, b)
		}
	}

	return ports.Page[domain.Backtest]{Items: out}, nil
}

func (r *repo) BacktestsIn(_ context.Context, statuses ...domain.BacktestStatus) ([]domain.Backtest, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var out []domain.Backtest

	for _, b := range r.list {
		if slices.Contains(statuses, b.Status) {
			out = append(out, b)
		}
	}

	return out, nil
}

func (r *repo) SaveBacktest(_ context.Context, b domain.Backtest) error {
	r.mu.Lock()

	for i := range r.list {
		if r.list[i].ID == b.ID {
			r.list[i].Status, r.list[i].Error, r.list[i].StartedAt, r.list[i].FinishedAt = b.Status, b.Error, b.StartedAt, b.FinishedAt
			r.list[i].Progress, r.list[i].Summary = b.Progress, b.Summary
		}
	}

	saves := r.saves
	r.mu.Unlock()

	if saves != nil {
		saves <- b
	}

	return nil
}

func (r *repo) AddEquity(_ context.Context, id domain.BacktestID, points []domain.EquityPoint) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.equity == nil {
		r.equity = map[domain.BacktestID][]domain.EquityPoint{}
	}

	// A point kept again at its time replaces it, as the database keeps them.
	for _, p := range points {
		i := slices.IndexFunc(r.equity[id], func(q domain.EquityPoint) bool { return q.At.Equal(p.At) })
		if i >= 0 {
			r.equity[id][i] = p
			continue
		}

		r.equity[id] = append(r.equity[id], p)
	}

	return nil
}

func (r *repo) Equity(_ context.Context, id domain.BacktestID) ([]domain.EquityPoint, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.equity[id]), nil
}

func (r *repo) DeleteBacktestsBefore(_ context.Context, before time.Time) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	n := len(r.list)
	r.list = slices.DeleteFunc(r.list, func(b domain.Backtest) bool { return !b.FinishedAt.IsZero() && b.FinishedAt.Before(before) })

	return int64(n - len(r.list)), nil
}

// runs keeps the executions the executor records.
type runs struct {
	mu   sync.Mutex
	list []domain.Execution
}

func (r *runs) Save(_ context.Context, e domain.Execution) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.list = append(r.list, e)

	return nil
}

func (r *runs) all() []domain.Execution {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Clone(r.list)
}

func (r *runs) BacktestRuns(_ context.Context, _ domain.WorkflowID, id domain.BacktestID, f ports.RunFilter) (ports.Page[domain.Execution], error) {
	out := []domain.Execution{}

	for _, e := range slices.Backward(r.all()) {
		switch {
		case e.Test == nil || e.Test.Backtest != id,
			f.Status != "" && e.Status != f.Status,
			!f.From.IsZero() && e.StartedAt.Before(f.From),
			!f.To.IsZero() && !e.StartedAt.Before(f.To):
			continue
		case len(f.Skipped) > 0 && !slices.ContainsFunc(e.Runs, func(n domain.NodeRun) bool {
			return n.Status == domain.NodeRunSucceeded && slices.Contains(f.Skipped, n.NodeID)
		}):
			continue
		}

		out = append(out, e)
	}

	return ports.Page[domain.Execution]{Items: out}, nil
}

func (r *runs) BacktestSent(_ context.Context, _ domain.WorkflowID, id domain.BacktestID, f ports.SentFilter) (ports.Page[ports.SentRow], error) {
	out := []ports.SentRow{}

	for _, e := range r.all() {
		if e.Test == nil || e.Test.Backtest != id {
			continue
		}

		for _, s := range e.Test.Sent {
			if (f.NodeID == "" || s.NodeID == f.NodeID) && (f.Kind == "" || s.Kind == f.Kind) {
				out = append(out, ports.SentRow{BacktestSent: domain.BacktestSent{Run: e.ID, Sent: s}, Personal: e.Test.Personal})
			}
		}
	}

	return ports.Page[ports.SentRow]{Items: out}, nil
}

// madeDatasets are the datasets made of backtests, as the datasets service would make
// them; off says an admin keeps the user from datasets, failAt fails the append that would
// take a dataset past so many rows.
type madeDatasets struct {
	mu      sync.Mutex
	limits  datasets.Limits
	off     bool
	failAt  int
	made    map[string][]json.RawMessage
	deleted []string
}

func (m *madeDatasets) Create(_ context.Context, owner domain.UserID, spec datasets.Spec) (domain.Dataset, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.off {
		return domain.Dataset{}, domain.ErrDataOff
	}

	if _, ok := m.made[spec.Name]; ok {
		return domain.Dataset{}, domain.ErrDatasetExists
	}

	if m.made == nil {
		m.made = map[string][]json.RawMessage{}
	}

	m.made[spec.Name] = []json.RawMessage{}

	return domain.Dataset{ID: domain.DatasetID("ds-" + spec.Name), OwnerID: owner, Name: spec.Name}, nil
}

func (m *madeDatasets) AppendTo(_ context.Context, d domain.Dataset, raw []json.RawMessage) (domain.Dataset, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.failAt > 0 && len(m.made[d.Name])+len(raw) > m.failAt {
		return domain.Dataset{}, domain.ErrDatasetFull
	}

	m.made[d.Name] = append(m.made[d.Name], raw...)
	d.Rows = len(m.made[d.Name])

	return d, nil
}

func (m *madeDatasets) Delete(_ context.Context, _ domain.UserID, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.made, name)
	m.deleted = append(m.deleted, name)

	return nil
}

func (m *madeDatasets) Limits() datasets.Limits { return m.limits }

// workflows is the one workflow the tests backtest, the user's. hide, when set, is how a
// run shows to a caller.
type workflows struct {
	of   func() *domain.Workflow
	hide func(auth.Principal, domain.Execution) domain.Execution
}

func (f workflows) Get(_ context.Context, p auth.Principal, id domain.WorkflowID) (domain.Workflow, error) {
	w := f.of()
	if w == nil || id != w.ID || p.User.ID != w.OwnerID {
		return domain.Workflow{}, domain.ErrNotFound
	}

	return *w, nil
}

func (f workflows) Backtestable(ctx context.Context, p auth.Principal, id domain.WorkflowID) (domain.Workflow, error) {
	return f.Get(ctx, p, id)
}

func (f workflows) ForCaller(p auth.Principal, e domain.Execution) domain.Execution {
	if f.hide != nil {
		return f.hide(p, e)
	}

	return e
}

// world is the nodes wired as the server wires them, the outside behind each port, and a
// backtests service over a fake Polymarket.
type world struct {
	out      *outside
	market   *pastMarket
	quotes   *quotes
	repo     *repo
	runs     *runs
	executor *engine.Executor
	registry *engine.Registry
	settings Settings
	svc      *Service
	workflow *domain.Workflow
	rows     *rows
	traders  *traderAPI
	today    *todaysPositions
	sky      *liveSky // the weather as it is now
	made     *madeDatasets
	// hide is how runs show to a caller, when set.
	hide func(auth.Principal, domain.Execution) domain.Execution
}

func user() auth.Principal {
	return auth.Principal{User: domain.User{ID: "u1"}}
}

func newWorld(t *testing.T) *world {
	t.Helper()

	o := &outside{}
	m := newPastMarket()
	util := observability.NoopUtility()
	trades := testruns.Trading{Real: realTrading{o}, Books: realBooks{}}

	w := &world{
		out: o, market: m, quotes: &quotes{}, repo: &repo{}, runs: &runs{}, rows: &rows{}, traders: &traderAPI{},
		today: &todaysPositions{}, sky: &liveSky{}, made: &madeDatasets{limits: datasets.Limits{Rows: 100_000}},
	}

	registry := engine.NewRegistry()
	require.NoError(t, nodes.Register(registry, nodes.Deps{
		Markets: testruns.Markets{Real: m}, Events: testruns.Events{Real: m}, OrderBooks: testruns.BookReads{Real: m},
		PriceHistory: testruns.History{Real: m}, Trades: testruns.Trades{Real: m}, Portfolios: testruns.Portfolios{Real: m},
		Positions: testruns.Positions{Real: w.today}, TradingRules: m,
		Orders: trades, Books: trades, Accounts: trades, Canceller: trades, Batches: trades, OrderEvents: trades,
		Messenger: testruns.Messenger{Real: realTelegram{o}}, Asker: testruns.Asker{Real: realTelegram{o}},
		Reminder: testruns.Reminder{Real: realTelegram{o}}, TelegramInbox: realTelegram{o},
		Webhooks:   testruns.Webhooks{Real: realWebhooks{o}},
		HTTP:       testruns.HTTP{Real: realHTTP{o}},
		Datasets:   testruns.Datasets{Real: realDatasets{o}},
		Weather:    testruns.Weather{Real: w.sky},
		Models:     models{},
		TaskAgents: agents{},
		Feed:       feeds{}, Traders: feeds{}, Hooks: feeds{},
		Logger: util.Logger,
	}))

	executor, err := engine.NewExecutor(util, registry, engine.WithRecorder(w.runs))
	require.NoError(t, err)

	w.executor, w.registry = executor, registry
	w.settings = Settings{
		On: true, MaxPeriod: 90 * day, MaxRuns: 10_000, Keep: 30 * day, Concurrency: 2, FillWindow: 5 * time.Minute,
		Spread: d("0.02"), MinInterval: time.Second,
	}

	w.svc = New(Deps{
		Repo: w.repo, Runs: w.runs, Types: registry, Executor: executor, MakeDatasets: w.made,
		Workflows: workflows{of: func() *domain.Workflow { return w.workflow }, hide: func(p auth.Principal, e domain.Execution) domain.Execution {
			if w.hide != nil {
				return w.hide(p, e)
			}

			return e
		}},
		Sandboxes: testruns.NewMaker(testruns.Reads{Logger: util.Logger}),
		Markets:   m, Events: m, History: m, Trades: m, Portfolios: m, Rules: m, Prices: NewPrices(m, func() time.Time { return now }),
		Traders: NewTraderTrades(w.traders, func() time.Time { return now }),
		Quotes:  w.quotes, Datasets: w.rows, Archive: m,
		Owned: func(_ context.Context, _ domain.UserID, wallet domain.WalletAddress) (bool, error) {
			return strings.EqualFold(string(wallet), "0xmine"), nil
		},
		Settings:     func() Settings { return w.settings },
		PaperBalance: func() decimal.Decimal { return d("1000") },
		Logger:       util.Logger,
		Now:          func() time.Time { return now },
	})

	return w
}

// backtest runs a backtest of wf from from to to through, as its turn would, and says what
// it came to.
func (w *world) backtest(t *testing.T, wf domain.Workflow, from, to time.Time) domain.Backtest {
	t.Helper()

	w.workflow = &wf

	b, err := w.svc.Start(context.Background(), user(), wf.ID, Ask{From: from, To: to})
	require.NoError(t, err)

	w.svc.execute(context.Background(), b, w.settings)

	got, err := w.repo.Backtest(context.Background(), b.ID)
	require.NoError(t, err)

	return got
}

// flagged says whether a summary has a flag of a kind, at a node or anywhere for "".
func flagged(s *domain.BacktestSummary, kind string, node domain.NodeID) bool {
	return slices.ContainsFunc(s.Flags, func(f domain.BacktestFlag) bool {
		return f.Kind == kind && (node == "" || f.NodeID == node)
	})
}
