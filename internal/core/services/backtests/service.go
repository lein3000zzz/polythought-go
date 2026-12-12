// Package backtests replays a workflow over a past period on a simulated clock: its
// triggers fire as they would have, its nodes read data as it was then, its orders fill on
// paper against history, nothing reaches the outside, and a summary comes out. A backtest
// is many test runs sharing one sandbox across the period: one paper account, one memory,
// one list of what it would have sent. Backtests run on the server in the background, one
// per user at a time, the rest queued.
package backtests

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/testruns"
)

// Settings are the admin's, read as each backtest starts.
type Settings struct {
	On          bool
	MaxPeriod   time.Duration
	MaxRuns     int
	Keep        time.Duration // how long a backtest is kept after it ends
	Concurrency int           // backtests running at once, each a different user's
	// FillWindow is how soon after an order a real trade must come to fill it.
	FillWindow time.Duration
	// Spread is the assumed spread, in dollars: where nothing recorded or traded says
	// what an order would have got, it fills at the historical price plus it for a buy,
	// or less it for a sell.
	Spread decimal.Decimal
	// MinInterval is the shortest interval schedules may use.
	MinInterval time.Duration
}

// maxQueued is the most backtests one user may have waiting or running at once.
const maxQueued = 5

// historyStart is where Polymarket's price history begins.
var historyStart = time.Date(2022, 11, 18, 0, 0, 0, 0, time.UTC)

// Executor runs the workflow, once a run.
type Executor interface {
	Execute(ctx context.Context, w domain.Workflow, trigger domain.NodeID, output engine.Ports, opts ...engine.ExecuteOption) (engine.Result, error)
}

// Workflows are the users' workflows, as the workflows service gives them.
type Workflows interface {
	Get(ctx context.Context, p auth.Principal, id domain.WorkflowID) (domain.Workflow, error)
	// Backtestable is the workflow as saved, checked as running it is, its credentials
	// the caller's to use.
	Backtestable(ctx context.Context, p auth.Principal, id domain.WorkflowID) (domain.Workflow, error)
	// ForCaller is a run as the caller may see it, the personal settings it ran with
	// hidden from tokens and agents not let see them.
	ForCaller(p auth.Principal, e domain.Execution) domain.Execution
}

// DatasetRows reads datasets' rows, as they are now and as they were before a time.
type DatasetRows interface {
	Latest(ctx context.Context, id domain.DatasetID, key string) (domain.DatasetRow, error)
	Newest(ctx context.Context, id domain.DatasetID, n int) ([]domain.DatasetRow, error)
	LatestBefore(ctx context.Context, id domain.DatasetID, key string, before time.Time) (domain.DatasetRow, error)
	NewestBefore(ctx context.Context, id domain.DatasetID, n int, before time.Time) ([]domain.DatasetRow, error)
}

type Deps struct {
	Repo      ports.BacktestRepository
	Runs      ports.BacktestRuns
	Workflows Workflows
	// Types are each owner's node types.
	Types     engine.Catalog
	Executor  Executor
	Sandboxes *testruns.Maker

	// What backtests read of Polymarket, as it is now, to make what was then.
	Markets    ports.MarketReader
	Events     ports.EventReader
	History    ports.PriceHistoryReader
	Trades     ports.TradeReader
	Portfolios ports.PortfolioReader
	Rules      ports.TradingRulesReader
	// Prices are past prices, shared by every backtest.
	Prices *Prices
	// Traders are traders' past trades, shared by every backtest: what Wallet activity
	// fires on, and what their positions are rebuilt from. Optional: without them, a
	// backtest refuses Wallet activity and anyone else's positions.
	Traders *TraderTrades
	// Quotes are the best bids and asks Polythought recorded; optional.
	Quotes ports.QuoteRepository
	// Archive is markets' past trades, which orders fill against; optional: without it,
	// or while an admin has it off, fills fall back to recorded quotes or the historical
	// price, flagged.
	Archive ports.TradeArchive
	// Datasets are users' datasets' rows; optional: without them, a backtest refuses to
	// read datasets.
	Datasets DatasetRows
	// MakeDatasets makes the datasets a backtest's trades or equity curve are saved as;
	// optional: without it, none are made.
	MakeDatasets DatasetMaker
	// Owned says whether an address is one of the owner's linked wallets.
	Owned func(ctx context.Context, owner domain.UserID, wallet domain.WalletAddress) (bool, error)
	// Weather is the weather as it was, shared by every backtest; optional: without it, a
	// backtest refuses to read the weather.
	Weather *Weather

	Settings     func() Settings
	PaperBalance func() decimal.Decimal
	// Personal are the names of a node type's personal settings, hidden from those who
	// may not see them.
	Personal func(nodeType string) []string
	Logger   logging.Logger
	Now      func() time.Time
}

type Service struct {
	deps Deps
	log  logging.Logger
	wake chan struct{}

	mu      sync.Mutex
	running map[domain.BacktestID]*running
	wg      sync.WaitGroup
}

// running is a backtest running now.
type running struct {
	owner  domain.UserID
	cancel context.CancelCauseFunc
}

// errCancelled is a backtest its owner cancelled.
var errCancelled = errors.New("cancelled")

func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}

	return &Service{
		deps: d, log: d.Logger.With("component", "backtests"), wake: make(chan struct{}, 1),
		running: map[domain.BacktestID]*running{},
	}
}

// Ask is a backtest asked for: a workflow's period, and what its paper account starts with.
type Ask struct {
	// From and To are the period to replay, From included and To not; To no later than now.
	From, To time.Time
	// Cash is what the account starts with; zero for what a paper account starts with.
	Cash decimal.Decimal
	// Version is the version of the workflow to replay, which must be the one saved now;
	// zero for whichever that is.
	Version int
}

// Start queues a backtest of one of the user's workflows, as saved, over a past period. It
// runs in the background once its turn comes: one per user at a time.
func (s *Service) Start(ctx context.Context, p auth.Principal, id domain.WorkflowID, a Ask) (domain.Backtest, error) {
	set := s.deps.Settings()
	if !set.On {
		return domain.Backtest{}, domain.ErrBacktestsOff
	}

	w, err := s.deps.Workflows.Backtestable(ctx, p, id)
	if err != nil {
		return domain.Backtest{}, err
	}

	if a.Version != 0 && a.Version != w.Version {
		return domain.Backtest{}, fmt.Errorf("%w: the workflow is at version %d now, not %d: save it, and backtest "+
			"the version saved", domain.ErrConflict, w.Version, a.Version)
	}

	if err := s.period(a, set); err != nil {
		return domain.Backtest{}, err
	}

	cash := a.Cash
	if cash.IsZero() {
		cash = s.deps.PaperBalance()
	}

	if !cash.IsPositive() {
		return domain.Backtest{}, fmt.Errorf("%w: the starting cash must be more than nothing", domain.ErrInvalidInput)
	}

	// Its plan is made again as it starts: this says now what keeps it from running.
	reg, err := s.deps.Types.For(ctx, w.OwnerID)
	if err != nil {
		return domain.Backtest{}, err
	}

	pl, err := planFor(reg, w, a.From.UTC(), set.MinInterval)
	if err != nil {
		return domain.Backtest{}, err
	}

	if err := s.canRead(pl); err != nil {
		return domain.Backtest{}, err
	}

	waiting, err := s.deps.Repo.BacktestsIn(ctx, domain.BacktestQueued, domain.BacktestRunning)
	if err != nil {
		return domain.Backtest{}, err
	}

	mine := 0

	for _, b := range waiting {
		if b.OwnerID == p.User.ID {
			mine++
		}
	}

	if mine >= maxQueued {
		return domain.Backtest{}, fmt.Errorf("%w: %d of your backtests are waiting or running already, the most there "+
			"may be", domain.ErrRateLimited, mine)
	}

	b := domain.Backtest{
		ID: domain.BacktestID(uuid.Must(uuid.NewV7()).String()), WorkflowID: w.ID, OwnerID: w.OwnerID, Workflow: w,
		From: a.From.UTC(), To: a.To.UTC(), Cash: cash, Status: domain.BacktestQueued, CreatedAt: s.deps.Now().UTC(),
	}

	if err := s.deps.Repo.CreateBacktest(ctx, b); err != nil {
		return domain.Backtest{}, err
	}

	s.log.Info(ctx, "Backtest queued", "backtest_id", b.ID, "workflow_id", w.ID, "user_id", p.User.ID,
		"from", b.From, "to", b.To)

	s.Wake()

	return b, nil
}

// period checks a backtest's period: in the past, after Polymarket's history begins, and
// no longer than the admin lets.
func (s *Service) period(a Ask, set Settings) error {
	now := s.deps.Now()

	switch {
	case a.From.IsZero() || a.To.IsZero():
		return fmt.Errorf("%w: give the period's start and end", domain.ErrInvalidInput)
	case !a.To.After(a.From):
		return fmt.Errorf("%w: the period must end after it starts", domain.ErrInvalidInput)
	case a.To.After(now):
		return fmt.Errorf("%w: the period must end by now: a backtest replays the past", domain.ErrInvalidInput)
	case a.From.Before(historyStart):
		return fmt.Errorf("%w: Polymarket's history begins %s", domain.ErrInvalidInput, historyStart.Format(time.DateOnly))
	case set.MaxPeriod > 0 && a.To.Sub(a.From) > set.MaxPeriod:
		return fmt.Errorf("%w: a backtest's period may be %s at the longest", domain.ErrInvalidInput, days(set.MaxPeriod))
	}

	return nil
}

// days says a duration in days, or hours under a day.
func days(d time.Duration) string {
	if d < day {
		return d.String()
	}

	n := int(d / day)
	if n == 1 {
		return "1 day"
	}

	return fmt.Sprintf("%d days", n)
}

// owned is a backtest of a workflow of the user's, that workflow's.
func (s *Service) owned(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID) (domain.Backtest, error) {
	b, err := s.deps.Repo.Backtest(ctx, id)
	if err != nil {
		return domain.Backtest{}, err
	}

	if b.OwnerID != p.User.ID || b.WorkflowID != wf {
		return domain.Backtest{}, domain.ErrNotFound
	}

	return b, nil
}

// Get is one of the workflow's backtests: how it stands, and what it came to so far.
func (s *Service) Get(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID) (domain.Backtest, error) {
	return s.owned(ctx, p, wf, id)
}

// Find is one of the user's backtests by its ID alone, of whichever workflow: for agents,
// which name a backtest by the ID they were given.
func (s *Service) Find(ctx context.Context, p auth.Principal, id domain.BacktestID) (domain.Backtest, error) {
	b, err := s.deps.Repo.Backtest(ctx, id)
	if err != nil {
		return domain.Backtest{}, err
	}

	if b.OwnerID != p.User.ID {
		return domain.Backtest{}, domain.ErrNotFound
	}

	return b, nil
}

// List is the workflow's backtests, the newest first.
func (s *Service) List(ctx context.Context, p auth.Principal, wf domain.WorkflowID, f ports.PageFilter) (ports.Page[domain.Backtest], error) {
	if _, err := s.deps.Workflows.Get(ctx, p, wf); err != nil {
		return ports.Page[domain.Backtest]{}, err
	}

	return s.deps.Repo.Backtests(ctx, wf, f)
}

// Cancel cancels a backtest that waits or runs: one waiting never starts, one running stops
// where it is, keeping what it came to so far.
func (s *Service) Cancel(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID) (domain.Backtest, error) {
	b, err := s.owned(ctx, p, wf, id)
	if err != nil {
		return domain.Backtest{}, err
	}

	if b.Status.Ended() {
		return b, nil
	}

	// Held while it is cancelled, so its turn cannot come meanwhile.
	s.mu.Lock()
	defer s.mu.Unlock()

	if r := s.running[id]; r != nil {
		r.cancel(errCancelled)
		return b, nil // it says so itself as it stops
	}

	b.Status, b.Error, b.FinishedAt = domain.BacktestCancelled, "Cancelled before it started.", s.deps.Now().UTC()
	if err := s.deps.Repo.SaveBacktest(ctx, b); err != nil {
		return domain.Backtest{}, err
	}

	s.log.Info(ctx, "Backtest cancelled", "backtest_id", id, "user_id", p.User.ID)

	return b, nil
}

// Wake has the queue looked at again at once: a backtest was asked for, or one ended.
func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// queuePoll is how often the queue is looked at anyway, as for a setting changed.
const queuePoll = 30 * time.Second

// Run starts the backtests waiting their turn until ctx is done: as many at once as the
// admin lets, one per user. Those the server was running as it last stopped have failed.
func (s *Service) Run(ctx context.Context) {
	s.orphans(ctx)

	t := time.NewTicker(queuePoll)
	defer t.Stop()

	for {
		s.startDue(ctx)

		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-t.C:
		}
	}
}

// Wait waits for the backtests running to stop, as the server shuts down.
func (s *Service) Wait() {
	s.wg.Wait()
}

// orphans fails the backtests left running as the server last stopped.
func (s *Service) orphans(ctx context.Context) {
	left, err := s.deps.Repo.BacktestsIn(ctx, domain.BacktestRunning)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn(ctx, "Backtests left running not read", logging.Err(err))
		}

		return
	}

	for _, b := range left {
		s.mu.Lock()
		_, mine := s.running[b.ID]
		s.mu.Unlock()

		if mine {
			continue
		}

		b.Status, b.Error, b.FinishedAt = domain.BacktestFailed, "The server stopped while it ran: start it again.", s.deps.Now().UTC()
		if err := s.deps.Repo.SaveBacktest(ctx, b); err != nil {
			s.log.Warn(ctx, "Backtest left running not failed", "backtest_id", b.ID, logging.Err(err))
		}
	}
}

// startDue starts the backtests whose turn came.
func (s *Service) startDue(ctx context.Context) {
	set := s.deps.Settings()
	if !set.On {
		return
	}

	queued, err := s.deps.Repo.BacktestsIn(ctx, domain.BacktestQueued)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn(ctx, "Backtests queued not read", logging.Err(err))
		}

		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	busy := map[domain.UserID]bool{}
	for _, r := range s.running {
		busy[r.owner] = true
	}

	for _, b := range queued {
		if len(s.running) >= max(set.Concurrency, 1) {
			return
		}

		if busy[b.OwnerID] {
			continue
		}

		// One cancelled since the queue was read does not start.
		if now, err := s.deps.Repo.Backtest(ctx, b.ID); err != nil || now.Status != domain.BacktestQueued {
			continue
		}

		rctx, cancel := context.WithCancelCause(ctx)
		s.running[b.ID] = &running{owner: b.OwnerID, cancel: cancel}
		busy[b.OwnerID] = true

		s.wg.Add(1)

		go func() {
			defer s.wg.Done()
			defer s.Wake()
			defer cancel(nil)

			s.execute(rctx, b, set)

			s.mu.Lock()
			delete(s.running, b.ID)
			s.mu.Unlock()
		}()
	}
}

// keepEvery is how often a running backtest saves how far it has come.
const keepEvery = 2 * time.Second

// execute runs a backtest whose turn came, through to its end, keeping how it goes.
func (s *Service) execute(ctx context.Context, b domain.Backtest, set Settings) {
	b.Status, b.StartedAt = domain.BacktestRunning, s.deps.Now().UTC()

	if err := s.deps.Repo.SaveBacktest(ctx, b); err != nil {
		s.log.Warn(ctx, "Backtest not started", "backtest_id", b.ID, logging.Err(err))
		return
	}

	s.log.Info(ctx, "Backtest started", "backtest_id", b.ID, "workflow_id", b.WorkflowID)

	sm, err := s.newSim(ctx, b, set)
	if err != nil {
		s.end(ctx, &b, nil, err)
		return
	}

	last := time.Now()
	sm.progress = func() {
		if time.Since(last) >= keepEvery {
			last = time.Now()
			sm.keep(ctx, &b)
		}
	}

	s.end(ctx, &b, sm, sm.run(ctx))
}

// end keeps how a backtest ended: what it came to, and why it stopped if it did.
func (s *Service) end(ctx context.Context, b *domain.Backtest, sm *sim, err error) {
	cause := context.Cause(ctx)

	switch {
	case errors.Is(cause, errCancelled):
		b.Status, b.Error = domain.BacktestCancelled, "Cancelled by its owner."
	case ctx.Err() != nil:
		b.Status, b.Error = domain.BacktestCancelled, "The server stopped while it ran: start it again."
	case err != nil:
		b.Status, b.Error = domain.BacktestFailed, failure(err)
	default:
		b.Status = domain.BacktestSucceeded
	}

	b.FinishedAt = s.deps.Now().UTC()

	if sm == nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()

		if err := s.deps.Repo.SaveBacktest(ctx, *b); err != nil {
			s.log.Warn(ctx, "Backtest not saved", "backtest_id", b.ID, logging.Err(err))
		}
	} else {
		sm.unpriced(context.WithoutCancel(ctx))
		sm.point(context.WithoutCancel(ctx), sm.clock.Now())
		// The report first: once it says it ended, the backtest has it.
		sm.saveReport(ctx, *b)
		sm.keep(ctx, b)
	}

	s.log.Info(ctx, "Backtest ended", "backtest_id", b.ID, "status", b.Status, "runs", b.Progress.Runs, "error", b.Error)
}

// failure is why a backtest failed, in its owner's words: what it could not read, say.
func failure(err error) string {
	msg := err.Error()
	if errors.Is(err, domain.ErrNotBacktestable) || errors.Is(err, domain.ErrInvalidInput) {
		msg = strings.TrimPrefix(strings.TrimPrefix(msg, domain.ErrNotBacktestable.Error()+": "), domain.ErrInvalidInput.Error()+": ")
	}

	return msg
}

// newSim makes a backtest's simulation: its plan, its clock at its period's start, and its
// sandbox, which every run shares.
func (s *Service) newSim(ctx context.Context, b domain.Backtest, set Settings) (*sim, error) {
	reg, err := s.deps.Types.For(ctx, b.OwnerID)
	if err != nil {
		return nil, err
	}

	p, err := planFor(reg, b.Workflow, b.From, set.MinInterval)
	if err != nil {
		return nil, err
	}

	if err := s.canRead(p); err != nil {
		return nil, err
	}

	sm := &sim{
		d: s, b: b, set: set, grain: grainFor(s.deps.Now(), b.From), clock: newClock(b.From, b.To), plan: p,
		markets: map[domain.MarketID]domain.Market{}, byToken: map[domain.TokenID]domain.MarketID{},
		worths: map[domain.WalletAddress]decimal.Decimal{}, archive: map[domain.MarketID]*archived{},
		used: map[string]decimal.Decimal{}, rebuilt: map[string]*rebuilt{}, traderDays: map[traderDay][]domain.Trade{},
		progress: func() {}, curve: newCurve(b.From, b.To.Sub(b.From)),
	}
	sm.flags.list = append(sm.flags.list, p.flags...)
	sm.sources()

	reads := &past{s: sm}
	pastReads := testruns.Past{
		Markets: reads, Events: reads, Books: reads, History: reads, Trades: reads, Portfolios: reads, Owned: s.deps.Owned,
	}

	if s.deps.Traders != nil {
		pastReads.Positions = reads
	}

	if s.deps.Datasets != nil {
		pastReads.Datasets = datasetsPast{s: sm}
	}

	if s.deps.Weather != nil {
		pastReads.Weather = pastWeather{s: sm}
	}

	sm.sb = s.deps.Sandboxes.NewBacktest(testruns.BacktestRun{
		Workflow: b.Workflow, Backtest: b.ID, Cash: b.Cash, Clock: sm.clock, Past: pastReads,
		Market: &market{s: sm}, Markets: reads, Rules: s.deps.Rules, Personal: s.personal(b.Workflow), Listen: sm.heard,
	})

	sm.replay = sm.sb.Trading().Replay()
	sm.clock.pass = sm.pass

	return sm, nil
}

// canRead says what of a plan's triggers the server cannot read the past for: Market
// activity's trades without a trade archive, Wallet activity without traders' trades.
func (s *Service) canRead(p plan) error {
	for _, tr := range p.triggers {
		switch {
		case tr.market != nil && tr.market.on[triggers.KindTrade] && s.deps.Archive == nil:
			return fmt.Errorf("%w: Market activity %q fires on trades, which a backtest reads from the trade archive, "+
				"and there is none here: take trade out of its events", domain.ErrNotBacktestable, tr.name)
		case tr.wallet != nil && s.deps.Traders == nil:
			return fmt.Errorf("%w: Wallet activity %q: traders' past trades cannot be read here", domain.ErrNotBacktestable, tr.name)
		}
	}

	return nil
}

// minPersonal is the shortest personal value hidden wherever it turns up, as test runs
// hide them.
const minPersonal = 8

// personal are the values of w's personal settings, each once.
func (s *Service) personal(w domain.Workflow) []string {
	if s.deps.Personal == nil {
		return nil
	}

	var out []string

	for _, n := range w.Nodes {
		for _, name := range s.deps.Personal(n.Type) {
			if v, ok := n.Params[name].(string); ok && len(strings.TrimSpace(v)) >= minPersonal && !contains(out, v) {
				out = append(out, v)
			}
		}
	}

	return out
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}

	return false
}

// Prune deletes the backtests that ended longer ago than the admin keeps them, with their
// runs.
func (s *Service) Prune(ctx context.Context) (int64, error) {
	keep := s.deps.Settings().Keep
	if keep <= 0 {
		return 0, nil
	}

	return s.deps.Repo.DeleteBacktestsBefore(ctx, s.deps.Now().Add(-keep))
}
