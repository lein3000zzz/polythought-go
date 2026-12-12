package testruns

import (
	"context"
	"slices"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
)

// A backtest is many test runs of one workflow over a past period, sharing one sandbox: one
// paper account, one memory, one plugin store. Its runs go by a simulated clock, and what
// its nodes read they read as it was then, through Past.

// Past is what a backtest's nodes read in place of the live market: each as of the
// backtest's simulated clock, hiding what was not known yet.
type Past struct {
	Markets    ports.MarketReader
	Events     ports.EventReader
	Books      ports.OrderBookReader
	History    ports.PriceHistoryReader
	Trades     ports.TradeReader
	Portfolios ports.PortfolioReader
	// Positions are anyone else's positions as they were at the clock, rebuilt from their
	// trades up to then. Nil refuses to read them.
	Positions ports.PositionReader
	// Datasets reads datasets' rows as they were: those recorded before the clock.
	Datasets DatasetReads
	// Weather reads forecasts as they were issued then, and airports' reports up to the
	// clock.
	Weather ports.WeatherReader
	// Owned says whether an address is one of the owner's linked wallets: a backtest
	// answers for those with its own account, and for anyone else's with Positions.
	Owned func(ctx context.Context, owner domain.UserID, wallet domain.WalletAddress) (bool, error)
}

// DatasetReads reads a dataset's rows as they were at a time: those recorded before it.
type DatasetReads interface {
	Latest(ctx context.Context, d domain.Dataset, key string) (domain.DatasetRow, error)
	Newest(ctx context.Context, d domain.Dataset, n int) ([]domain.DatasetRow, error)
}

// BacktestRun is what a backtest's sandbox is for.
type BacktestRun struct {
	Workflow domain.Workflow
	Backtest domain.BacktestID
	// Cash is what its paper account starts with.
	Cash decimal.Decimal
	// Clock is its simulated clock, which its orders and what it keeps go by.
	Clock ports.Clock
	// Past is what its nodes read, as of the clock.
	Past Past
	// Market is where its orders fill: the past, as of the clock. Markets and Rules are
	// what they keep to, as of the clock too.
	Market  trading.PaperMarket
	Markets ports.MarketReader
	Rules   ports.TradingRulesReader
	// Listen hears what happens to its orders after the runs that placed them.
	Listen func(domain.OrderEvent)
	// Personal are the values of its personal settings, hidden from those who may not see
	// them in its runs' records.
	Personal []string
}

// backtest is what a sandbox keeps of the backtest it is for.
type backtest struct {
	id   domain.BacktestID
	past Past
}

// NewBacktest is the sandbox a backtest's runs share, its paper account opening with
// b.Cash at the start of its period.
func (m *Maker) NewBacktest(b BacktestRun) *Sandbox {
	l, mem := newLedger(), newMemory()

	l.mark() // its first run's record has what changed from its start

	return &Sandbox{
		run: Run{Workflow: b.Workflow, Personal: b.Personal}, now: b.Clock.Now, balance: b.Cash,
		ledger: l, memory: mem, store: newStore(), past: &backtest{id: b.Backtest, past: b.Past},
		// As a test run's, with nothing live; but its time is the backtest's, and its
		// orders fill against the past.
		trading: trading.New(trading.Deps{
			Ledger: l, Books: b.Past.Books, Rules: b.Rules, Markets: b.Markets, Logger: m.reads.Logger,
			PaperBalance: func() decimal.Decimal { return b.Cash }, Now: b.Clock.Now,
			LiveOn: func() bool { return false }, Claims: mem, Market: b.Market, Listen: b.Listen,
		}),
	}
}

// Trading is the backtest's own trading service: its orders, holdings, and their fills
// as its clock moves on.
func (s *Sandbox) Trading() *trading.Service {
	return s.trading
}

// BeginRun starts a run of the backtest: what its record keeps is what this run sends and
// notes, and the orders placed or changed since the run before, as the past filled them
// between runs too. What earlier runs sent is let go of: each kept it in its own record.
func (s *Sandbox) BeginRun() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.sent, s.notes, s.kept = nil, nil, 0
}

// Account is the backtest's paper account now: its cash, and its holdings with shares.
func (s *Sandbox) Account(ctx context.Context) (decimal.Decimal, []domain.Holding) {
	cash := s.balance
	if a, err := s.ledger.PaperAccount(ctx, s.run.Workflow.ID); err == nil {
		cash = a.Cash
	}

	return cash, s.ledger.holdingsWhere(func(h domain.Holding) bool { return h.Shares.IsPositive() })
}

// Orders are every order of the backtest's, the oldest first.
func (s *Sandbox) Orders() []domain.PlacedOrder {
	return s.ledger.ordersWhere(func(domain.PlacedOrder) bool { return true })
}

// Sent is what the run so far would have sent.
func (s *Sandbox) Sent() []domain.Sent {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.sent)
}

// backtestReport is what one run of a backtest did instead of acting: the account as it
// left it, the orders placed or changed since the run before, what it would have sent and
// its notes.
func (s *Sandbox) backtestReport(ctx context.Context) *domain.TestRun {
	cash, holdings := s.Account(ctx)

	acc := domain.TestAccount{
		StartedWith: s.balance, Cash: cash, Holdings: holdings,
		Orders: s.ledger.touchedOrders(),
	}

	s.ledger.mark() // the next run's record starts here

	s.mu.Lock()
	defer s.mu.Unlock()

	return &domain.TestRun{
		Account: acc, Sent: slices.Clone(s.sent), Notes: slices.Clone(s.notes), Personal: slices.Clone(s.run.Personal),
		Backtest: s.past.id,
	}
}
