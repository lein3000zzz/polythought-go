package backtests

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/testruns"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
)

// sim is one backtest as it runs: its clock, its sandbox, what it read of Polymarket, and
// what it flags.
type sim struct {
	d     *Service
	b     domain.Backtest
	set   Settings
	grain time.Duration
	clock *clock
	flags flags
	sb    *testruns.Sandbox
	plan  plan

	// replay fills its resting orders as past trades come.
	replay *trading.Replay

	mu      sync.Mutex
	markets map[domain.MarketID]domain.Market // as Polymarket has them now
	byToken map[domain.TokenID]domain.MarketID
	worths  map[domain.WalletAddress]decimal.Decimal
	archive map[domain.MarketID]*archived
	used    map[string]decimal.Decimal // what of each past trade its orders took
	pending []domain.OrderEvent        // what happened to its orders, for Order activity
	inRun   bool                       // a run is going: the clock moves only by its Waits

	// rebuilt are other traders' holdings as of the clock, by wallet in lower case,
	// rebuilt from their trades as the clock moves on.
	rebuiltMu sync.Mutex
	rebuilt   map[string]*rebuilt
	// traderDays are the traders' days of fills it read.
	traderDays map[traderDay][]domain.Trade

	// progress is told after each run and each step of the clock, to keep how far it has
	// come every so often.
	progress func()

	// What it has come to.
	runs    int
	tally   tally
	stopped string

	// curve is its equity as it went; saved how many of its points are kept so far.
	curveMu sync.Mutex
	curve   *curve
	saved   int
}

// flag keeps something the backtest did otherwise than the past would have, at the node
// whose work is under ctx, and notes it on that run's record.
func (s *sim) flag(ctx context.Context, kind, text string) {
	node := ports.NodeAt(ctx)
	s.flags.add(kind, node, text)

	if sb := ports.SandboxOf(ctx); sb != nil && node != "" {
		sb.Note(node, text)
	}
}

// remember keeps a market as Polymarket has it now, and its tokens'.
func (s *sim) remember(m domain.Market) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.markets[m.ID]; !ok {
		s.markets[m.ID] = m
	}

	for _, o := range m.Outcomes {
		if o.TokenID != "" {
			s.byToken[o.TokenID] = m.ID
		}
	}
}

// market is a market as Polymarket has it now, read once.
func (s *sim) market(ctx context.Context, id domain.MarketID) (domain.Market, error) {
	s.mu.Lock()
	m, ok := s.markets[id]
	s.mu.Unlock()

	if ok {
		return m, nil
	}

	m, err := s.d.deps.Markets.GetMarket(ctx, id)
	if err != nil {
		return domain.Market{}, err
	}

	s.remember(m)

	return m, nil
}

// tokenMarket is the market a token is an outcome of, if one was read.
func (s *sim) tokenMarket(token domain.TokenID) domain.MarketID {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.byToken[token]
}

// marketOfToken is the market a token is an outcome of, read if it was not.
func (s *sim) marketOfToken(ctx context.Context, token domain.TokenID) (domain.Market, error) {
	if id := s.tokenMarket(token); id != "" {
		return s.market(ctx, id)
	}

	yes, no := true, false

	for _, closed := range []*bool{&no, &yes} {
		page, err := s.d.deps.Markets.ListMarkets(ctx, ports.MarketFilter{TokenIDs: []domain.TokenID{token}, Closed: closed, Limit: 1})
		if err != nil {
			return domain.Market{}, err
		}

		if len(page.Items) > 0 {
			s.remember(page.Items[0])
			return page.Items[0], nil
		}
	}

	return domain.Market{}, domain.ErrNotFound
}

// tick is a token's market's tick size, a cent when it is not known.
func (s *sim) tick(ctx context.Context, token domain.TokenID) decimal.Decimal {
	if m, err := s.marketOfToken(ctx, token); err == nil && m.TickSize.IsPositive() {
		return m.TickSize
	}

	return hundredth
}

// quote is the best bid and ask Polythought recorded for a token at t, while it was fresh:
// the recorder writes one at least hourly while it records a token, so one older is a gap
// in recording, not a quiet market.
func (s *sim) quote(ctx context.Context, token domain.TokenID, t time.Time) (domain.Quote, bool, error) {
	if s.d.deps.Quotes == nil {
		return domain.Quote{}, false, nil
	}

	q, err := s.d.deps.Quotes.QuoteAt(ctx, token, t)

	switch {
	case errors.Is(err, domain.ErrNotFound):
		return domain.Quote{}, false, nil
	case err != nil:
		return domain.Quote{}, false, err
	case t.Sub(q.At) > quoteFresh:
		return domain.Quote{}, false, nil
	}

	return q, true, nil
}

// worth is what a trader's portfolio is worth now, read once for the whole backtest.
func (s *sim) worth(ctx context.Context, wallet domain.WalletAddress) (decimal.Decimal, error) {
	s.mu.Lock()
	w, ok := s.worths[wallet]
	s.mu.Unlock()

	if ok {
		return w, nil
	}

	if s.d.deps.Portfolios == nil {
		return decimal.Zero, fmt.Errorf("%w: a portfolio's value", testruns.ErrNotInBacktest)
	}

	w, err := s.d.deps.Portfolios.PortfolioValue(ctx, wallet)
	if err != nil {
		return decimal.Zero, err
	}

	s.mu.Lock()
	s.worths[wallet] = w
	s.mu.Unlock()

	return w, nil
}

// trigger is one of the workflow's triggers, as the backtest fires it.
type trigger struct {
	node   domain.NodeID
	name   string
	params engine.Params
	next   func(after time.Time) time.Time // a schedule's
	due    time.Time                       // a schedule's next time; zero for none
	orders bool                            // Order activity
	market *marketSpec                     // Market activity's settings
	wallet *walletSpec                     // Wallet activity's
	src    source                          // Market and Wallet activity's events from the past
}

// marketSpec is a Market activity trigger's settings.
type marketSpec struct {
	tokens []domain.TokenID
	on     map[string]bool
	batch  time.Duration
}

// walletSpec is a Wallet activity trigger's settings: the traders it follows.
type walletSpec struct {
	wallets []domain.WalletAddress
}

// sources makes the sources of the workflow's Market and Wallet activity triggers.
func (s *sim) sources() {
	for _, tr := range s.plan.triggers {
		switch {
		case tr.market != nil:
			tr.src = &marketSource{s: s, node: tr.node, name: tr.name, tokens: tr.market.tokens, on: tr.market.on, batch: tr.market.batch}
		case tr.wallet != nil:
			tr.src = &walletSource{s: s, node: tr.node, params: tr.params, wallets: tr.wallet.wallets}
		}
	}
}

// run replays the backtest's period, its runs one after the other in its simulated time,
// and says what it came to: every trigger's events merged in time order, on the one
// clock. It stops early as ctx is done, or at its runs' cap.
func (s *sim) run(ctx context.Context) error {
	ctx = ports.WithClock(ctx, s.clock)
	ctx = ports.WithUser(ctx, s.b.OwnerID)

	s.point(ctx, s.b.From)

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		tr, due, err := s.nextDue(ctx)
		if err != nil {
			return err
		}

		if tr == nil || !due.Before(s.b.To) {
			return s.advance(ctx, s.b.To)
		}

		if err := s.advance(ctx, due); err != nil {
			return err
		}

		if s.capped() {
			return nil
		}

		if err := s.fire(ctx, tr, due); err != nil {
			return err
		}

		if s.capped() {
			return nil
		}
	}
}

// nextDue is the trigger that fires next, and when: the earliest, and of those at the same
// time the first in the workflow. Nil for none.
func (s *sim) nextDue(ctx context.Context) (*trigger, time.Time, error) {
	var (
		first *trigger
		next  time.Time
	)

	for _, tr := range s.plan.triggers {
		var due time.Time

		switch {
		case tr.next != nil:
			due = tr.due
		case tr.src != nil:
			at, err := tr.src.next(ctx)
			if err != nil {
				return nil, time.Time{}, err
			}

			due = at
		}

		if !due.IsZero() && (first == nil || due.Before(next)) {
			first, next = tr, due
		}
	}

	return first, next, nil
}

// advance moves the clock on to t, doing what falls due on the way, and running the
// workflow's Order activity at each time something happens to its orders.
func (s *sim) advance(ctx context.Context, t time.Time) error {
	for {
		if err := s.clock.move(ctx, t); err != nil {
			return err
		}

		s.progress()

		if err := s.events(ctx); err != nil {
			return err
		}

		if !s.clock.Now().Before(t) || s.capped() {
			return nil
		}
	}
}

// fire runs a trigger due then, as the clock came to it.
func (s *sim) fire(ctx context.Context, tr *trigger, due time.Time) error {
	if tr.src == nil {
		return s.fireSchedule(ctx, tr, due)
	}

	out, err := tr.src.take(ctx)
	if err != nil {
		return err
	}

	// A run going on in a Wait carried the clock past it: live, it would have started a
	// run at once, beside that one.
	if s.clock.Now().After(due) {
		s.flags.add(domain.FlagNote, tr.node, "Some of its events came while a run was still going, in a Wait, and "+
			"started their run once that one ended: live, they would have started one at once, beside it.")
	}

	if err := s.execute(ctx, tr.node, out); err != nil {
		return err
	}

	return s.events(ctx)
}

// fireSchedule runs a schedule at due, when the clock came to it; and says when it fires
// next.
func (s *sim) fireSchedule(ctx context.Context, tr *trigger, due time.Time) error {
	at := s.clock.Now()

	if err := s.execute(ctx, tr.node, triggers.ScheduleFired(at, due, false)); err != nil {
		return err
	}

	// A time that came while the run was still going is passed over, as a real schedule
	// drops it.
	after := s.clock.Now()
	tr.due = tr.next(due)

	if !tr.due.IsZero() && tr.due.Before(after) {
		for !tr.due.IsZero() && tr.due.Before(after) {
			tr.due = tr.next(tr.due)
		}

		s.flags.add(domain.FlagDropped, tr.node, "A time of this schedule came while a run was still going, as a Wait "+
			"went on, and was passed over, as a real schedule drops it.")
	}

	return s.events(ctx)
}

// execute runs the workflow once from a trigger, at the clock, in the backtest's sandbox.
func (s *sim) execute(ctx context.Context, node domain.NodeID, out engine.Ports) error {
	s.sb.BeginRun()
	s.running(true)

	res, err := s.d.deps.Executor.Execute(ctx, s.b.Workflow, node, out,
		engine.KeepSamples(), engine.By(domain.Actor{}), engine.InSandbox(s.sb), engine.Skip(s.plan.skip...))

	s.running(false)

	if err != nil {
		return err
	}

	s.runs++
	s.tally.add(res.Execution, s.plan.skip)

	// The claims it made are held only by the orders placed for their items now.
	s.sb.Trading().RunEnded(context.WithoutCancel(ctx), s.b.Workflow.ID, res.Execution.ID)

	s.point(ctx, s.clock.Now())
	s.progress()

	return ctx.Err()
}

// running says a run is going, or no longer.
func (s *sim) running(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.inRun = on
}

// capped says the backtest's runs reached the most it may have, noting it once.
func (s *sim) capped() bool {
	if s.runs < s.set.MaxRuns {
		return false
	}

	if s.stopped == "" {
		s.stopped = fmt.Sprintf("Stopped at %s, at the most runs a backtest may have, %d.",
			s.clock.Now().UTC().Format(time.RFC3339), s.set.MaxRuns)
	}

	return true
}

// point values the account at t, for its equity curve: after each run, fill and payout,
// and at each of the curve's buckets while it holds something or has orders resting.
func (s *sim) point(ctx context.Context, t time.Time) {
	cash, equity := s.worthAt(ctx, t)

	s.curveMu.Lock()
	defer s.curveMu.Unlock()

	s.curve.add(domain.EquityPoint{At: t.UTC(), Cash: cash, Equity: equity})
}

// worthAt is the account's cash, and its cash and holdings at their last prices known at
// t. A holding with no price then counts at nothing.
func (s *sim) worthAt(ctx context.Context, t time.Time) (decimal.Decimal, decimal.Decimal) {
	cash, holdings := s.sb.Account(ctx)
	equity := cash

	for _, h := range holdings {
		pt, ok, err := s.d.deps.Prices.At(ctx, h.TokenID, s.grain, t)
		if err != nil || !ok {
			continue
		}

		equity = equity.Add(h.Shares.Mul(pt.Price))
	}

	return cash, equity
}

// summary is what the backtest came to so far: its money, its runs and orders, and its
// flags. Open positions count at their last prices known at the clock.
func (s *sim) summary(ctx context.Context) *domain.BacktestSummary {
	at := s.clock.Now()
	cash, equity := s.worthAt(ctx, at)

	sum := &domain.BacktestSummary{
		StartCash: s.b.Cash, Cash: cash, EndEquity: equity, PnL: equity.Sub(s.b.Cash), Runs: s.runs,
		Grain: s.grain, Stopped: s.stopped, Flags: s.flags.all(),
	}

	for _, o := range s.sb.Orders() {
		if o.Type == domain.OrderSettle {
			sum.Payouts++
			continue
		}

		sum.Orders++

		for _, f := range o.Fills {
			if f.Status != domain.FillFailed {
				sum.Fills++
			}
		}
	}

	slices.SortStableFunc(sum.Flags, func(a, b domain.BacktestFlag) int { return cmp.Compare(a.Kind, b.Kind) })

	return sum
}

// unpriced flags the holdings that have no price at the end, counted at nothing.
func (s *sim) unpriced(ctx context.Context) {
	_, holdings := s.sb.Account(ctx)

	for _, h := range holdings {
		if _, ok, err := s.d.deps.Prices.At(ctx, h.TokenID, s.grain, s.clock.Now()); err == nil && !ok {
			s.flags.add(domain.FlagNote, "", fmt.Sprintf("Holding %s had no price at the end and counts at nothing.", h.TokenID))
		}
	}
}

// keep saves how the backtest stands, and the equity points not kept yet.
func (s *sim) keep(ctx context.Context, b *domain.Backtest) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	b.Progress = domain.BacktestProgress{At: s.clock.Now(), Runs: s.runs}
	b.Summary = s.summary(ctx)

	if err := s.d.deps.Repo.SaveBacktest(ctx, *b); err != nil {
		s.d.log.Warn(ctx, "Backtest not saved", "backtest_id", b.ID, logging.Err(err))
	}

	// The points of the bucket now may still change, until it is over.
	s.curveMu.Lock()
	points := s.curve.finished()
	if b.Status.Ended() {
		points = s.curve.points()
	}
	s.curveMu.Unlock()

	if len(points) > s.saved {
		if err := s.d.deps.Repo.AddEquity(ctx, b.ID, points[s.saved:]); err != nil {
			s.d.log.Warn(ctx, "Backtest's equity not saved", "backtest_id", b.ID, logging.Err(err))
			return
		}

		s.saved = len(points)
	}
}

// saveReport works out the backtest's report at its end, and keeps it with its orders.
func (s *sim) saveReport(ctx context.Context, b domain.Backtest) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	r, orders := s.report(ctx)

	if err := s.d.deps.Repo.SaveReport(ctx, b.ID, r, orders); err != nil {
		s.d.log.Warn(ctx, "Backtest's report not saved", "backtest_id", b.ID, logging.Err(err))
	}
}

// report is what the backtest came to at the clock, and its orders, as many as are kept.
func (s *sim) report(ctx context.Context) (domain.BacktestReport, []domain.PlacedOrder) {
	at := s.clock.Now()
	_, equity := s.worthAt(ctx, at)
	_, holdings := s.sb.Account(ctx)

	prices := map[domain.TokenID]decimal.Decimal{}

	for _, h := range holdings {
		if pt, ok, err := s.d.deps.Prices.At(ctx, h.TokenID, s.grain, at); err == nil && ok {
			prices[h.TokenID] = pt.Price
		}
	}

	s.curveMu.Lock()
	points := s.curve.points()
	s.curveMu.Unlock()

	orders := s.sb.Orders()

	r := buildReport(reportInput{
		startCash: s.b.Cash, endEquity: equity, orders: orders, prices: prices, points: points, tally: &s.tally,
		names: s.names,
	})

	return r, orders[:min(len(orders), domain.MaxReportOrders)]
}

// names says a market's question and an outcome's label, from the markets it read.
func (s *sim) names(market domain.MarketID, token domain.TokenID) (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if market == "" {
		market = s.byToken[token]
	}

	m, ok := s.markets[market]
	if !ok {
		return "", ""
	}

	o, _ := m.Outcome(token)

	return m.Question, o.Label
}
