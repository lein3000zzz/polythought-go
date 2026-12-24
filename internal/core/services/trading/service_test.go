package trading_test

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

// ledger keeps the books in memory, as the database would.
type ledger struct {
	mu       sync.Mutex
	accounts map[domain.WorkflowID]domain.PaperAccount
	holdings map[domain.HoldingKey]domain.Holding
	orders   []domain.PlacedOrder
	read     map[domain.OrderID]bool // the orders a read of all open paper orders found

	failRecord error // when set, recording fails
}

// all is a copy of the orders recorded.
func (l *ledger) all() []domain.PlacedOrder {
	l.mu.Lock()
	defer l.mu.Unlock()

	return slices.Clone(l.orders)
}

func newLedger() *ledger {
	return &ledger{
		accounts: map[domain.WorkflowID]domain.PaperAccount{}, holdings: map[domain.HoldingKey]domain.Holding{},
		read: map[domain.OrderID]bool{},
	}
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

func (l *ledger) Holdings(context.Context, domain.WorkflowID) ([]domain.Holding, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []domain.Holding
	for _, h := range l.holdings {
		out = append(out, h)
	}

	return out, nil
}

func (l *ledger) Spent(context.Context, domain.WorkflowID, domain.TradingMode, time.Time) (decimal.Decimal, error) {
	return decimal.Zero, nil
}

func (l *ledger) OwnerSpent(_ context.Context, owner domain.UserID, mode domain.TradingMode, since time.Time) (decimal.Decimal, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	spent := decimal.Zero

	for _, o := range l.orders {
		if o.OwnerID != owner || o.Mode != mode || o.Side != domain.SideBuy {
			continue
		}

		for _, f := range o.Fills {
			at := cmp.Or(f.At, o.CreatedAt) // by when it filled (R6)
			if f.Status != domain.FillFailed && !at.Before(since) {
				spent = spent.Add(f.Dollars).Add(f.Fee)
			}
		}
	}

	return spent, nil
}

func (l *ledger) OwnerUnsettled(_ context.Context, owner domain.UserID, mode domain.TradingMode) ([]domain.PlacedOrder, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []domain.PlacedOrder

	for _, o := range l.orders {
		if o.OwnerID == owner && o.Mode == mode && (o.Status == domain.OrderOpen || o.Status == domain.OrderPending) {
			out = append(out, o)
		}
	}

	return out, nil
}

// OwnerExposure names each workflow "Copy <id>", as OwnerOrders does.
func (l *ledger) OwnerExposure(_ context.Context, owner domain.UserID, mode domain.TradingMode, market domain.MarketID) (ports.Exposure, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out ports.Exposure

	for _, o := range l.orders {
		if o.OwnerID == owner && o.Mode == mode && o.Side == domain.SideBuy && (market == "" || o.MarketID == market) &&
			(o.Status == domain.OrderOpen || o.Status == domain.OrderPending) {
			out.Buys = append(out.Buys, ports.LoggedOrder{PlacedOrder: o, Workflow: "Copy " + string(o.WorkflowID)})
		}
	}

	for _, h := range l.holdings {
		if h.OwnerID == owner && h.Mode == mode && h.Shares.IsPositive() && (market == "" || h.MarketID == market) {
			out.Holdings = append(out.Holdings, ports.NamedHolding{Holding: h, Workflow: "Copy " + string(h.WorkflowID)})
		}
	}

	slices.SortFunc(out.Holdings, func(a, b ports.NamedHolding) int {
		return cmp.Or(cmp.Compare(a.MarketID, b.MarketID), cmp.Compare(a.TokenID, b.TokenID), cmp.Compare(a.WorkflowID, b.WorkflowID))
	})

	return out, nil
}

func (l *ledger) OwnerOrders(_ context.Context, owner domain.UserID, f ports.OrderLogFilter) (ports.Page[ports.LoggedOrder], error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var page ports.Page[ports.LoggedOrder]

	for _, o := range slices.Backward(l.orders) {
		if o.OwnerID != owner || o.Mode != f.Mode || (f.WalletID != "" && o.WalletID != f.WalletID) ||
			(f.WorkflowID != "" && o.WorkflowID != f.WorkflowID) || (f.Status != "" && o.Status != f.Status) ||
			(f.By == ports.ByYou && !o.By.IsUser()) || (strings.HasPrefix(f.By, ports.ByGrant) && string(o.By.GrantID) != strings.TrimPrefix(f.By, ports.ByGrant)) {
			continue
		}

		page.Items = append(page.Items, ports.LoggedOrder{PlacedOrder: o, Workflow: "Copy " + string(o.WorkflowID)})
	}

	return page, nil
}

func (l *ledger) OwnerActors(_ context.Context, owner domain.UserID, mode domain.TradingMode) ([]domain.Actor, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []domain.Actor

	for _, o := range l.orders {
		if o.OwnerID == owner && o.Mode == mode && !o.By.IsUser() &&
			!slices.ContainsFunc(out, func(a domain.Actor) bool { return a.GrantID == o.By.GrantID && a.TokenID == o.By.TokenID }) {
			out = append(out, domain.Actor{GrantID: o.By.GrantID, TokenID: o.By.TokenID, Name: o.By.Name})
		}
	}

	return out, nil
}

func (l *ledger) OpenHoldings(_ context.Context, mode domain.TradingMode) ([]domain.Holding, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []domain.Holding
	for _, h := range l.holdings {
		if h.Mode == mode && h.Shares.IsPositive() {
			out = append(out, h)
		}
	}

	return out, nil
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

func (l *ledger) OwnerHoldings(_ context.Context, owner domain.UserID) ([]domain.Holding, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []domain.Holding

	for _, h := range l.holdings {
		if h.OwnerID == owner {
			out = append(out, h)
		}
	}

	return out, nil
}

// TradingOwners are those with an account or a holding.
func (l *ledger) TradingOwners(context.Context) ([]domain.UserID, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []domain.UserID

	for _, a := range l.accounts {
		if !slices.Contains(out, a.OwnerID) {
			out = append(out, a.OwnerID)
		}
	}

	for _, h := range l.holdings {
		if !slices.Contains(out, h.OwnerID) {
			out = append(out, h.OwnerID)
		}
	}

	return out, nil
}

// OwnerTraderTotals has paper orders count since their account's reset, as Postgres does.
func (l *ledger) OwnerTraderTotals(_ context.Context, owner domain.UserID) ([]domain.TraderTotal, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	type key struct {
		w      domain.WorkflowID
		mode   domain.TradingMode
		trader domain.WalletAddress
	}

	by := map[key]*domain.TraderTotal{}

	for _, o := range l.orders {
		reset := l.accounts[o.WorkflowID].ResetAt
		if o.OwnerID != owner || len(o.Fills) == 0 || o.Type == domain.OrderSettle ||
			(o.Mode == domain.ModePaper && o.CreatedAt.Before(reset)) {
			continue
		}

		k := key{o.WorkflowID, o.Mode, o.Trader}

		t, ok := by[k]
		if !ok {
			t = &domain.TraderTotal{WorkflowID: o.WorkflowID, Mode: o.Mode, Trader: o.Trader}
			by[k] = t
		}

		_, dollars, _ := o.Totals()
		t.Orders++
		t.Volume = t.Volume.Add(dollars)

		for _, f := range o.Fills {
			if at := cmp.Or(f.At, o.CreatedAt); t.First.IsZero() || at.Before(t.First) {
				t.First = at
			}
		}
	}

	var out []domain.TraderTotal
	for _, t := range by {
		out = append(out, *t)
	}

	return out, nil
}

func (l *ledger) TraderTotals(_ context.Context, _ domain.WorkflowID, _ domain.TradingMode, since time.Time) ([]domain.TraderTotal, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	by := map[domain.WalletAddress]*domain.TraderTotal{}

	for _, o := range l.orders {
		if len(o.Fills) == 0 || o.Type == domain.OrderSettle || o.CreatedAt.Before(since) {
			continue
		}

		t, ok := by[o.Trader]
		if !ok {
			t = &domain.TraderTotal{Trader: o.Trader}
			by[o.Trader] = t
		}

		_, dollars, _ := o.Totals()
		t.Orders++
		t.Volume = t.Volume.Add(dollars)
	}

	var out []domain.TraderTotal
	for _, t := range by {
		out = append(out, *t)
	}

	return out, nil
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

func (l *ledger) Record(_ context.Context, o domain.PlacedOrder, c *ports.LedgerChange) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.failRecord != nil {
		return l.failRecord
	}

	if c != nil {
		if o.Mode == domain.ModePaper {
			a := l.accounts[o.WorkflowID]
			if a.Cash.Add(c.Cash).IsNegative() {
				return domain.ErrNotEnoughCash
			}

			a.Cash = a.Cash.Add(c.Cash)
			l.accounts[o.WorkflowID] = a
		}

		h := c.Holding
		h.OwnerID = o.OwnerID
		l.holdings[h.Key()] = h
	}

	o.Claims = slices.Clone(o.Claims)
	l.orders = append(l.orders, o)

	return nil
}

func (l *ledger) Orders(context.Context, domain.WorkflowID, ports.PageFilter) (ports.Page[domain.PlacedOrder], error) {
	return ports.Page[domain.PlacedOrder]{Items: l.orders}, nil
}

func (l *ledger) OrdersOf(_ context.Context, k domain.HoldingKey) ([]domain.PlacedOrder, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []domain.PlacedOrder
	for _, o := range l.orders {
		if o.WorkflowID == k.WorkflowID && o.Mode == k.Mode && o.Trader == k.Trader && o.TokenID == k.TokenID {
			out = append(out, o)
		}
	}

	return out, nil
}

func (l *ledger) Following(_ context.Context, since time.Time) ([]domain.PlacedOrder, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []domain.PlacedOrder
	for _, o := range l.orders {
		settling := o.Status == domain.OrderPending
		for _, f := range o.Fills {
			settling = settling || !f.Status.Final()
		}

		if o.Mode == domain.ModeLive && !o.CreatedAt.Before(since) && settling {
			out = append(out, o)
		}
	}

	return out, nil
}

func (l *ledger) Update(_ context.Context, o domain.PlacedOrder, c *ports.LedgerChange) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	for i, have := range l.orders {
		if have.ID != o.ID {
			continue
		}

		if c != nil {
			if o.Mode == domain.ModePaper {
				a := l.accounts[o.WorkflowID]
				if a.Cash.Add(c.Cash).IsNegative() {
					return domain.ErrNotEnoughCash
				}

				a.Cash = a.Cash.Add(c.Cash)
				l.accounts[o.WorkflowID] = a
			}

			held := c.Holding
			held.OwnerID = o.OwnerID
			l.holdings[held.Key()] = held
		}

		o.Claims = have.Claims // as the database leaves them
		l.orders[i] = o

		return nil
	}

	return domain.ErrNotFound
}

func (l *ledger) Order(_ context.Context, id domain.OrderID) (domain.PlacedOrder, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	for _, o := range l.orders {
		if o.ID == id {
			return o, nil
		}
	}

	return domain.PlacedOrder{}, domain.ErrNotFound
}

func (l *ledger) Claiming(_ context.Context, w domain.WorkflowID) ([]domain.PlacedOrder, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []domain.PlacedOrder

	for _, o := range l.orders {
		if (w == "" || o.WorkflowID == w) && slices.ContainsFunc(o.Claims, func(c domain.Claim) bool { return c.State == domain.ClaimPending }) {
			out = append(out, o)
		}
	}

	return out, nil
}

func (l *ledger) SetClaims(_ context.Context, id domain.OrderID, claims []domain.Claim) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	for i, o := range l.orders {
		if o.ID == id {
			l.orders[i].Claims = slices.Clone(claims)
			return nil
		}
	}

	return domain.ErrNotFound
}

func (l *ledger) OpenOrders(_ context.Context, mode domain.TradingMode) ([]domain.PlacedOrder, error) {
	open := l.open("", mode)

	if mode == domain.ModePaper {
		l.mu.Lock()
		defer l.mu.Unlock()

		for _, o := range open {
			l.read[o.ID] = true
		}
	}

	return open, nil
}

// wasRead is whether a read of all open paper orders found each of the orders.
func (l *ledger) wasRead(ids ...domain.OrderID) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	for _, id := range ids {
		if !l.read[id] {
			return false
		}
	}

	return true
}

func (l *ledger) WorkflowOpenOrders(_ context.Context, w domain.WorkflowID, mode domain.TradingMode) ([]domain.PlacedOrder, error) {
	return l.open(w, mode), nil
}

func (l *ledger) open(w domain.WorkflowID, mode domain.TradingMode) []domain.PlacedOrder {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []domain.PlacedOrder
	for _, o := range l.orders {
		if o.Status == domain.OrderOpen && o.Mode == mode && (w == "" || o.WorkflowID == w) {
			out = append(out, o)
		}
	}

	return out
}

type books struct{ book domain.OrderBook }

func (b books) OrderBooks(_ context.Context, tokens ...domain.TokenID) ([]domain.OrderBook, error) {
	book := b.book
	book.TokenID = tokens[0]

	return []domain.OrderBook{book}, nil
}

type rules struct{ asked []domain.MarketID }

func (r *rules) TradingRules(_ context.Context, m domain.MarketID) (domain.TradingRules, error) {
	r.asked = append(r.asked, m)

	return domain.TradingRules{
		MarketID: m, TickSize: d("0.01"), MinOrderSize: d("5"),
		Fees: domain.FeeSchedule{Rate: d("0.04"), Exponent: d("1")},
	}, nil
}

// markets knows t-yes's market, 0xm: open unless resolved says otherwise.
type markets struct{ resolved bool }

func (markets) ListMarkets(_ context.Context, f ports.MarketFilter) (ports.Page[domain.Market], error) {
	if len(f.TokenIDs) == 1 && f.TokenIDs[0] == "t-yes" {
		return ports.Page[domain.Market]{Items: []domain.Market{{ID: "0xm"}}}, nil
	}

	return ports.Page[domain.Market]{}, nil
}

func (m markets) GetMarket(_ context.Context, id domain.MarketID) (domain.Market, error) {
	if id != "0xm" {
		return domain.Market{}, domain.ErrNotFound
	}

	market := domain.Market{ID: id, Question: "Will it?", Status: domain.MarketOpen, Outcomes: []domain.Outcome{
		{TokenID: "t-yes", Label: "Yes", Price: d("0.49")}, {TokenID: "t-no", Label: "No", Price: d("0.51")},
	}}

	if m.resolved {
		market.Status = domain.MarketResolved
		market.Outcomes[0].Price, market.Outcomes[1].Price = d("1"), d("0")
	}

	return market, nil
}

func (markets) GetMarketBySlug(context.Context, string) (domain.Market, error) {
	return domain.Market{}, domain.ErrNotFound
}

// workflows has one workflow, alice's.
type workflows struct{}

func (workflows) Get(_ context.Context, p auth.Principal, id domain.WorkflowID) (domain.Workflow, error) {
	if p.User.ID != "alice" || id != "wf" {
		return domain.Workflow{}, domain.ErrNotFound
	}

	return domain.Workflow{ID: id, OwnerID: "alice"}, nil
}

var at = time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)

func newService(l *ledger, r *rules) *trading.Service {
	return trading.New(trading.Deps{
		Ledger: l, Rules: r, Markets: markets{}, Workflows: workflows{}, Logger: observability.NoopUtility().Logger,
		Books: books{book: domain.OrderBook{
			Asks: []domain.Level{{Price: d("0.50"), Size: d("100")}},
			Bids: []domain.Level{{Price: d("0.48"), Size: d("100")}},
		}},
		PaperBalance: func() decimal.Decimal { return d("100") },
		Now:          func() time.Time { return at },
	})
}

const (
	alice = domain.WalletAddress("0x5f3C00000000000000000000000000000000A1b2")
	bob   = domain.WalletAddress("0x91D000000000000000000000000000000000C7e4")
)

func order(side domain.Side, trader domain.WalletAddress, shares string) domain.OrderRequest {
	return domain.OrderRequest{
		WorkflowID: "wf", OwnerID: "alice", NodeID: "copy", Mode: domain.ModePaper, Trader: trader, TraderLabel: "label",
		TokenID: "t-yes", Side: side, Type: domain.OrderFAK, Price: d("0.45"), Shares: d(shares),
	}
}

func TestPaperOrders(t *testing.T) {
	ctx := context.Background()

	t.Run("a buy opens the paper account and the trader's holding", func(t *testing.T) {
		l, r := newLedger(), &rules{}
		svc := newService(l, r)

		req := order(domain.SideBuy, alice, "20")
		req.Price = d("0.50")

		o, err := svc.Place(ctx, req)
		require.NoError(t, err)

		assert.Equal(t, domain.OrderFilled, o.Status)
		assert.Equal(t, domain.MarketID("0xm"), o.MarketID, "found from the token")
		assert.Equal(t, []domain.MarketID{"0xm"}, r.asked)

		a := l.accounts["wf"]
		assert.Equal(t, "100", a.StartedWith.String())
		assert.Equal(t, "89.8", a.Cash.String(), "$10 and a $0.20 fee")

		h := l.holdings[domain.HoldingKey{WorkflowID: "wf", Mode: domain.ModePaper, Trader: alice, TokenID: "t-yes"}]
		assert.Equal(t, "20", h.Shares.String())
		assert.Equal(t, "10.2", h.Cost.String())
		require.Len(t, l.orders, 1)
	})

	t.Run("copies of different traders are held apart (D92)", func(t *testing.T) {
		l := newLedger()
		svc := newService(l, &rules{})

		buy := order(domain.SideBuy, alice, "20")
		buy.Price = d("0.50")
		_, err := svc.Place(ctx, buy)
		require.NoError(t, err)

		o, err := svc.Place(ctx, order(domain.SideSell, bob, "10"))
		require.NoError(t, err)
		assert.Equal(t, domain.OrderRefused, o.Status, "Bob's copy holds nothing")
		assert.Contains(t, o.Reason, "not enough shares: 10 to sell, 0 held copying label")

		o, err = svc.Place(ctx, order(domain.SideSell, alice, "10"))
		require.NoError(t, err)
		assert.Equal(t, domain.OrderFilled, o.Status)
		assert.Equal(t, "94.50016", l.accounts["wf"].Cash.String(), "$4.80 back, less a fee of 10 × 0.04 × 0.48 × 0.52")
	})

	t.Run("not enough paper cash refuses the order, and says so", func(t *testing.T) {
		l := newLedger()
		svc := newService(l, &rules{})

		req := order(domain.SideBuy, "", "0")
		req.Price, req.Shares, req.Dollars = d("0.50"), decimal.Zero, d("150")

		o, err := svc.Place(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, domain.OrderRefused, o.Status)
		assert.Equal(t, "not enough paper cash: $150.00 for it, $100.00 left", o.Reason,
			"all it may spend, as the CLOB checks, though the book has only $50 within its price")
		assert.Empty(t, o.Fills)
		assert.Equal(t, "100", l.accounts["wf"].Cash.String())
		assert.Len(t, l.orders, 1, "kept, with why")
	})

	t.Run("the workflow's mode, whatever the request says", func(t *testing.T) {
		l := newLedger()
		svc := newService(l, &rules{})

		live := order(domain.SideBuy, alice, "10")
		live.Mode, live.Price = domain.ModeLive, d("0.50")

		o, err := svc.Place(ctx, live)
		require.NoError(t, err)
		assert.Equal(t, domain.ModePaper, o.Mode, "it trades on paper")
		assert.Equal(t, domain.OrderFilled, o.Status)
	})

	t.Run("refused before the book: rules, types", func(t *testing.T) {
		l := newLedger()
		svc := newService(l, &rules{})

		small := order(domain.SideBuy, alice, "4")
		postOnly := order(domain.SideBuy, alice, "10")
		postOnly.PostOnly = true
		unknown := order(domain.SideBuy, alice, "10")
		unknown.TokenID = "t-nobody"

		for req, want := range map[*domain.OrderRequest]string{
			&small:    "under the market's least order of 5",
			&postOnly: "only orders that rest on the book, GTC and GTD, can be post-only",
			&unknown:  "no market trades this token",
		} {
			o, err := svc.Place(ctx, *req)
			require.NoError(t, err)
			assert.Equal(t, domain.OrderRefused, o.Status)
			assert.Contains(t, o.Reason, want)
		}

		assert.Empty(t, l.accounts, "refused before the book: no account opened")
	})

	t.Run("an order the book cannot fill is kept, unfilled", func(t *testing.T) {
		l := newLedger()

		o, err := newService(l, &rules{}).Place(ctx, order(domain.SideBuy, alice, "10")) // asks at 0.50, limit 0.45
		require.NoError(t, err)
		assert.Equal(t, domain.OrderUnfilled, o.Status)
		assert.Len(t, l.orders, 1)
	})
}

func TestBooksAreTheOwners(t *testing.T) {
	svc := newService(newLedger(), &rules{})
	ctx := context.Background()

	_, open, start, err := svc.PaperAccount(ctx, auth.Principal{User: domain.User{ID: "alice"}}, "wf")
	require.NoError(t, err)
	assert.False(t, open, "no paper order yet")
	assert.Equal(t, "100", start.String())

	_, err = svc.Orders(ctx, auth.Principal{User: domain.User{ID: "bob"}}, "wf", ports.PageFilter{})
	require.ErrorIs(t, err, domain.ErrNotFound)

	_, err = svc.Holdings(ctx, auth.Principal{User: domain.User{ID: "bob"}}, "wf")
	require.ErrorIs(t, err, domain.ErrNotFound)
}
