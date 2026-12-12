package testruns

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

var _ ports.Ledger = (*ledger)(nil)

// ledger keeps a test run's books in memory: its paper account, orders and holdings. It
// holds nothing else, so whatever a run reads of them is its own; it goes with the run.
type ledger struct {
	mu       sync.Mutex
	accounts map[domain.WorkflowID]domain.PaperAccount
	holdings map[domain.HoldingKey]domain.Holding
	orders   []domain.PlacedOrder // the oldest first

	// touched are the orders placed or changed since the mark: a backtest's run's.
	touched map[domain.OrderID]bool
}

func newLedger() *ledger {
	return &ledger{accounts: map[domain.WorkflowID]domain.PaperAccount{}, holdings: map[domain.HoldingKey]domain.Holding{}}
}

func (l *ledger) PaperAccount(_ context.Context, w domain.WorkflowID) (domain.PaperAccount, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	a, ok := l.accounts[w]
	if !ok {
		return a, domain.ErrNotFound
	}

	return a, nil
}

func (l *ledger) OpenPaperAccount(_ context.Context, a domain.PaperAccount) (domain.PaperAccount, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if have, ok := l.accounts[a.WorkflowID]; ok {
		return have, nil
	}

	l.accounts[a.WorkflowID] = a

	return a, nil
}

func (l *ledger) Holding(_ context.Context, k domain.HoldingKey) (domain.Holding, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	h, ok := l.holdings[k]
	if !ok {
		return h, domain.ErrNotFound
	}

	return h, nil
}

func (l *ledger) Holdings(_ context.Context, w domain.WorkflowID) ([]domain.Holding, error) {
	return l.holdingsWhere(func(h domain.Holding) bool { return h.WorkflowID == w }), nil
}

func (l *ledger) OpenHoldings(_ context.Context, mode domain.TradingMode) ([]domain.Holding, error) {
	return l.holdingsWhere(func(h domain.Holding) bool { return h.Mode == mode && h.Shares.IsPositive() }), nil
}

func (l *ledger) OwnerHoldings(_ context.Context, owner domain.UserID) ([]domain.Holding, error) {
	return l.holdingsWhere(func(h domain.Holding) bool { return h.OwnerID == owner }), nil
}

// holdingsWhere are the holdings that match, in a steady order.
func (l *ledger) holdingsWhere(match func(domain.Holding) bool) []domain.Holding {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []domain.Holding

	for _, h := range l.holdings {
		if match(h) {
			out = append(out, h)
		}
	}

	slices.SortFunc(out, func(a, b domain.Holding) int {
		return cmp.Or(cmp.Compare(a.TokenID, b.TokenID), cmp.Compare(a.Trader, b.Trader), cmp.Compare(a.Mode, b.Mode))
	})

	return out
}

func (l *ledger) OwnerPaperAccounts(_ context.Context, owner domain.UserID) ([]domain.PaperAccount, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []domain.PaperAccount

	for _, a := range l.accounts {
		if a.OwnerID == owner {
			out = append(out, a)
		}
	}

	return out, nil
}

func (l *ledger) TradingOwners(context.Context) ([]domain.UserID, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []domain.UserID

	for _, a := range l.accounts {
		if !slices.Contains(out, a.OwnerID) {
			out = append(out, a.OwnerID)
		}
	}

	return out, nil
}

func (l *ledger) TraderTotals(_ context.Context, w domain.WorkflowID, mode domain.TradingMode, since time.Time) ([]domain.TraderTotal, error) {
	return l.totals(func(o domain.PlacedOrder) bool {
		return o.WorkflowID == w && o.Mode == mode && !o.CreatedAt.Before(since)
	}), nil
}

func (l *ledger) OwnerTraderTotals(_ context.Context, owner domain.UserID) ([]domain.TraderTotal, error) {
	return l.totals(func(o domain.PlacedOrder) bool { return o.OwnerID == owner }), nil
}

// totals are the filled orders that match, by workflow, mode and trader.
func (l *ledger) totals(match func(domain.PlacedOrder) bool) []domain.TraderTotal {
	l.mu.Lock()
	defer l.mu.Unlock()

	type key struct {
		w      domain.WorkflowID
		mode   domain.TradingMode
		trader domain.WalletAddress
	}

	var (
		keys []key
		by   = map[key]*domain.TraderTotal{}
	)

	for _, o := range l.orders {
		if len(o.Fills) == 0 || o.Type == domain.OrderSettle || !match(o) {
			continue
		}

		k := key{o.WorkflowID, o.Mode, o.Trader}

		t, ok := by[k]
		if !ok {
			t = &domain.TraderTotal{WorkflowID: o.WorkflowID, Mode: o.Mode, Trader: o.Trader}
			by[k] = t
			keys = append(keys, k)
		}

		_, dollars, _ := o.Totals()
		t.Orders++
		t.Volume = t.Volume.Add(dollars)
	}

	out := make([]domain.TraderTotal, 0, len(keys))
	for _, k := range keys {
		out = append(out, *by[k])
	}

	return out
}

func (l *ledger) ResetPaperAccount(_ context.Context, a domain.PaperAccount) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if _, ok := l.accounts[a.WorkflowID]; !ok {
		return domain.ErrNotFound
	}

	l.accounts[a.WorkflowID] = a

	for k, h := range l.holdings {
		if h.WorkflowID == a.WorkflowID && h.Mode == domain.ModePaper {
			delete(l.holdings, k)
		}
	}

	return nil
}

func (l *ledger) Spent(_ context.Context, w domain.WorkflowID, mode domain.TradingMode, since time.Time) (decimal.Decimal, error) {
	return l.spent(func(o domain.PlacedOrder) bool { return o.WorkflowID == w && o.Mode == mode }, since), nil
}

func (l *ledger) OwnerSpent(_ context.Context, owner domain.UserID, mode domain.TradingMode, since time.Time) (decimal.Decimal, error) {
	return l.spent(func(o domain.PlacedOrder) bool { return o.OwnerID == owner && o.Mode == mode }, since), nil
}

// spent is what the buys that match spent since then, fees included, by when their fills
// happened, as the database counts it.
func (l *ledger) spent(match func(domain.PlacedOrder) bool, since time.Time) decimal.Decimal {
	l.mu.Lock()
	defer l.mu.Unlock()

	spent := decimal.Zero

	for _, o := range l.orders {
		if o.Side != domain.SideBuy || !match(o) {
			continue
		}

		for _, f := range o.Fills {
			if at := cmp.Or(f.At, o.CreatedAt); f.Status != domain.FillFailed && !at.Before(since) {
				spent = spent.Add(f.Dollars).Add(f.Fee)
			}
		}
	}

	return spent
}

func (l *ledger) OwnerUnsettled(_ context.Context, owner domain.UserID, mode domain.TradingMode) ([]domain.PlacedOrder, error) {
	return l.ordersWhere(func(o domain.PlacedOrder) bool {
		return o.OwnerID == owner && o.Mode == mode && (o.Status == domain.OrderOpen || o.Status == domain.OrderPending)
	}), nil
}

// OwnerExposure is what the run's account has in a mode: its holdings with shares in them
// and its buys resting or pending, in one market when market is set. It has nothing of the
// owner's other workflows, nor of this one's real books.
func (l *ledger) OwnerExposure(_ context.Context, owner domain.UserID, mode domain.TradingMode, market domain.MarketID) (ports.Exposure, error) {
	var out ports.Exposure

	for _, o := range l.ordersWhere(func(o domain.PlacedOrder) bool {
		return o.OwnerID == owner && o.Mode == mode && o.Side == domain.SideBuy &&
			(o.Status == domain.OrderOpen || o.Status == domain.OrderPending) && (market == "" || o.MarketID == market)
	}) {
		out.Buys = append(out.Buys, ports.LoggedOrder{PlacedOrder: o})
	}

	for _, h := range l.holdingsWhere(func(h domain.Holding) bool {
		return h.OwnerID == owner && h.Mode == mode && h.Shares.IsPositive() && (market == "" || h.MarketID == market)
	}) {
		out.Holdings = append(out.Holdings, ports.NamedHolding{Holding: h})
	}

	return out, nil
}

func (l *ledger) OwnerOrders(_ context.Context, owner domain.UserID, f ports.OrderLogFilter) (ports.Page[ports.LoggedOrder], error) {
	orders := l.ordersWhere(func(o domain.PlacedOrder) bool {
		return o.OwnerID == owner && o.Mode == f.Mode && (f.WorkflowID == "" || o.WorkflowID == f.WorkflowID) &&
			(f.Status == "" || o.Status == f.Status)
	})

	var page ports.Page[ports.LoggedOrder]
	for _, o := range slices.Backward(orders) {
		page.Items = append(page.Items, ports.LoggedOrder{PlacedOrder: o})
	}

	return page, nil
}

func (l *ledger) OwnerActors(context.Context, domain.UserID, domain.TradingMode) ([]domain.Actor, error) {
	return nil, nil
}

func (l *ledger) Record(_ context.Context, o domain.PlacedOrder, c *ports.LedgerChange) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if err := l.change(o, c); err != nil {
		return err
	}

	o.Claims = slices.Clone(o.Claims)
	l.orders = append(l.orders, o)
	l.touch(o.ID)

	return nil
}

func (l *ledger) Update(_ context.Context, o domain.PlacedOrder, c *ports.LedgerChange) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	i := slices.IndexFunc(l.orders, func(have domain.PlacedOrder) bool { return have.ID == o.ID })
	if i < 0 {
		return domain.ErrNotFound
	}

	if err := l.change(o, c); err != nil {
		return err
	}

	o.Claims = l.orders[i].Claims // as the database leaves them
	l.orders[i] = o
	l.touch(o.ID)

	return nil
}

func (l *ledger) Claiming(_ context.Context, w domain.WorkflowID) ([]domain.PlacedOrder, error) {
	return l.ordersWhere(func(o domain.PlacedOrder) bool {
		return (w == "" || o.WorkflowID == w) &&
			slices.ContainsFunc(o.Claims, func(c domain.Claim) bool { return c.State == domain.ClaimPending })
	}), nil
}

func (l *ledger) SetClaims(_ context.Context, id domain.OrderID, claims []domain.Claim) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	i := slices.IndexFunc(l.orders, func(have domain.PlacedOrder) bool { return have.ID == id })
	if i < 0 {
		return domain.ErrNotFound
	}

	l.orders[i].Claims = slices.Clone(claims)

	return nil
}

// change does what a filled order does to the books, as the database does: its lock held.
func (l *ledger) change(o domain.PlacedOrder, c *ports.LedgerChange) error {
	if c == nil {
		return nil
	}

	if o.Mode == domain.ModePaper {
		a := l.accounts[o.WorkflowID]
		if a.Cash.Add(c.Cash).IsNegative() {
			return domain.ErrNotEnoughCash
		}

		a.Cash = a.Cash.Add(c.Cash)
		l.accounts[o.WorkflowID] = a
	}

	if c.Holding.Shares.IsNegative() {
		return domain.ErrNotEnoughShares
	}

	h := c.Holding
	h.OwnerID = o.OwnerID
	l.holdings[h.Key()] = h

	return nil
}

func (l *ledger) Orders(_ context.Context, w domain.WorkflowID, f ports.PageFilter) (ports.Page[domain.PlacedOrder], error) {
	orders := l.ordersWhere(func(o domain.PlacedOrder) bool { return o.WorkflowID == w })
	slices.Reverse(orders)

	if f.Limit > 0 && len(orders) > f.Limit {
		orders = orders[:f.Limit]
	}

	return ports.Page[domain.PlacedOrder]{Items: orders}, nil
}

func (l *ledger) OrdersOf(_ context.Context, k domain.HoldingKey) ([]domain.PlacedOrder, error) {
	return l.ordersWhere(func(o domain.PlacedOrder) bool {
		return o.WorkflowID == k.WorkflowID && o.Mode == k.Mode && o.Trader == k.Trader && o.TokenID == k.TokenID
	}), nil
}

// Following has nothing: a test run's orders are never live.
func (l *ledger) Following(context.Context, time.Time) ([]domain.PlacedOrder, error) {
	return nil, nil
}

func (l *ledger) Order(_ context.Context, id domain.OrderID) (domain.PlacedOrder, error) {
	orders := l.ordersWhere(func(o domain.PlacedOrder) bool { return o.ID == id })
	if len(orders) == 0 {
		return domain.PlacedOrder{}, domain.ErrNotFound
	}

	return orders[0], nil
}

func (l *ledger) OpenOrders(_ context.Context, mode domain.TradingMode) ([]domain.PlacedOrder, error) {
	return l.ordersWhere(func(o domain.PlacedOrder) bool { return o.Status == domain.OrderOpen && o.Mode == mode }), nil
}

func (l *ledger) WorkflowOpenOrders(_ context.Context, w domain.WorkflowID, mode domain.TradingMode) ([]domain.PlacedOrder, error) {
	return l.ordersWhere(func(o domain.PlacedOrder) bool {
		return o.Status == domain.OrderOpen && o.Mode == mode && o.WorkflowID == w
	}), nil
}

// ordersWhere are the orders that match, the oldest first.
// mark starts counting the orders placed or changed from now, for a backtest's run.
func (l *ledger) mark() {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.touched = map[domain.OrderID]bool{}
}

// touch counts an order as placed or changed since the mark, if there is one. The caller
// holds the lock.
func (l *ledger) touch(id domain.OrderID) {
	if l.touched != nil {
		l.touched[id] = true
	}
}

// touchedOrders are the orders placed or changed since the mark, the oldest first.
func (l *ledger) touchedOrders() []domain.PlacedOrder {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []domain.PlacedOrder

	for _, o := range l.orders {
		if l.touched[o.ID] {
			out = append(out, o)
		}
	}

	return out
}

func (l *ledger) ordersWhere(match func(domain.PlacedOrder) bool) []domain.PlacedOrder {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []domain.PlacedOrder

	for _, o := range l.orders {
		if match(o) {
			out = append(out, o)
		}
	}

	return out
}
