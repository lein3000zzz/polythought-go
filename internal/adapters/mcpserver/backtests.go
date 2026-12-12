package mcpserver

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/backtests"
)

// Backtests: a saved workflow replayed over a past period on a simulated clock, in the
// background, changing nothing real. test_workflow runs one item now; a backtest runs a
// period of them, and reports what they came to.

// Backtests is what the backtest tools use: the backtests service.
type Backtests interface {
	Start(ctx context.Context, p auth.Principal, id domain.WorkflowID, a backtests.Ask) (domain.Backtest, error)
	Find(ctx context.Context, p auth.Principal, id domain.BacktestID) (domain.Backtest, error)
	List(ctx context.Context, p auth.Principal, wf domain.WorkflowID, f ports.PageFilter) (ports.Page[domain.Backtest], error)
	Mine(ctx context.Context, p auth.Principal, f ports.PageFilter) (ports.Page[domain.Backtest], error)
	Report(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID) (backtests.Report, error)
	Runs(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID, q backtests.RunQuery) (ports.Page[domain.Execution], error)
	Cancel(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID) (domain.Backtest, error)
	SaveAsDataset(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID, table, name string) (domain.Dataset, error)
	Compare(ctx context.Context, p auth.Principal, a, b domain.BacktestID) (backtests.Comparison, error)
}

const (
	// maxBacktestWait is the longest get_backtest waits for a backtest to end: under the
	// minute some clients wait for a call, as wait_for_task's wait is.
	maxBacktestWait = 50
	// backtestPoll is how often a wait reads the backtest again: a running one keeps how
	// far it came every two seconds.
	backtestPoll = time.Second

	tradesPage = 10 // trades get_backtest gives unless asked
	tradesMost = 50 // trades it may give
	// marketsShown are the markets get_backtest gives, the largest gain or loss first.
	marketsShown = 10
	// flagsBudget is how much of get_backtest's answer its flags may take, as JSON; its
	// trades take what room the rest leaves under answerBudget.
	flagsBudget  = 8 << 10
	answerBudget = maxResult - 2<<10
)

type backtestWorkflowOut struct {
	ID      string `json:"id"`
	Name    string `json:"name" jsonschema:"as saved when the backtest was asked for"`
	Version int    `json:"version" jsonschema:"the version it replays, as saved when it was asked for"`
}

type backtestProgressOut struct {
	Percent int        `json:"percent" jsonschema:"how much of its period it has replayed, 0 to 100"`
	At      *time.Time `json:"at,omitempty" jsonschema:"the simulated time it has reached; absent before it starts"`
	Runs    int        `json:"runs"`
}

type backtestOut struct {
	ID       string              `json:"id" jsonschema:"the backtest's ID, which the other backtest tools take"`
	Status   string              `json:"status" jsonschema:"queued: waiting its turn, one of the user's runs at a time; running; succeeded; failed, error says why; cancelled"`
	Workflow backtestWorkflowOut `json:"workflow"`
	From     time.Time           `json:"from" jsonschema:"the period's start, included"`
	To       time.Time           `json:"to" jsonschema:"the period's end, not included"`
	Cash     string              `json:"cash" jsonschema:"what its paper account started with, in dollars"`
	Progress backtestProgressOut `json:"progress"`
	// PnL is the summary's, so far while it runs.
	PnL        string     `json:"pnl,omitempty" jsonschema:"its end equity less its starting cash, in dollars, so far while it runs; absent before it starts"`
	Error      string     `json:"error,omitempty" jsonschema:"why it failed or was cancelled"`
	CreatedAt  time.Time  `json:"createdAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	// Untrusted is the workflow's name where another user wrote it, from their library
	// entry.
	Untrusted Untrusted `json:"untrusted,omitempty" jsonschema:"workflowName: the workflow's name, where another user wrote it, from their library entry it was made from"`
}

func backtestOf(b domain.Backtest) backtestOut {
	out := backtestOut{
		ID: string(b.ID), Status: string(b.Status),
		Workflow: backtestWorkflowOut{ID: string(b.WorkflowID), Name: b.Workflow.Name, Version: b.Workflow.Version},
		From:     b.From, To: b.To, Cash: dollars(b.Cash), Error: b.Error, CreatedAt: b.CreatedAt,
		FinishedAt: optionalTime(b.FinishedAt),
		Progress:   backtestProgressOut{At: optionalTime(b.Progress.At), Runs: b.Progress.Runs},
	}

	if b.Workflow.Borrowed.Name {
		out.Workflow.Name, out.Untrusted = domain.BorrowedText, Untrusted{"workflowName": b.Workflow.Name}
	}

	if span := b.To.Sub(b.From); span > 0 && !b.Progress.At.IsZero() {
		out.Progress.Percent = int(min(max(b.Progress.At.Sub(b.From)*100/span, 0), 100))
	}

	if b.Status == domain.BacktestSucceeded {
		out.Progress.Percent = 100
	}

	if b.Summary != nil {
		out.PnL = dollars(b.Summary.PnL)
	}

	return out
}

// dollars is an amount in dollars, to the cent.
func dollars(d decimal.Decimal) string { return d.StringFixed(2) }

type backtestFlagOut struct {
	Kind  string `json:"kind" jsonschema:"lookahead: read as it is now; live: a node ran live, seeing today; skipped; assumedFill: filled at the historical price and the assumed spread; recordedFill: against a recorded best bid or ask; noTrades: no past trades to fill against; queue: a resting order with no recorded depth; copySizing: a trader's portfolio value as it is now; dropped: a schedule's time passed over; assumedBook: a book made of the price; reconstructed: a trader's positions rebuilt from their trades; weather: read with a limit; note"`
	Node  string `json:"node,omitempty" jsonschema:"the node it is about; absent for the whole backtest"`
	Text  string `json:"text"`
	Count int    `json:"count" jsonschema:"how many times it happened"`
}

type backtestSummaryOut struct {
	StartCash string `json:"startCash"`
	Cash      string `json:"cash" jsonschema:"its paper cash at the end, or now while it runs"`
	EndEquity string `json:"endEquity" jsonschema:"its cash and open positions, each at its last price known"`
	PnL       string `json:"pnl" jsonschema:"its end equity less its starting cash"`
	Runs      int    `json:"runs"`
	Orders    int    `json:"orders" jsonschema:"placed, refused ones included"`
	Fills     int    `json:"fills"`
	Payouts   int    `json:"payouts" jsonschema:"holdings paid out at 1 or 0 a share as their markets resolved"`
	Grain     int    `json:"grainSeconds" jsonschema:"the step of the prices it went by, and so how late a price may be: a price counts only once its bucket ended"`
	Stopped   string `json:"stopped,omitempty" jsonschema:"why it ended before its period did"`
	// Flags are where it could not be wholly true to the past.
	Flags     []backtestFlagOut `json:"flags" jsonschema:"where it could not be wholly true to the past, each with how many times: weigh them before you trust its numbers"`
	FlagsLeft int               `json:"flagsLeft,omitempty" jsonschema:"more flags, not shown for room: the web report lists every one"`
}

func backtestSummaryOf(s *domain.BacktestSummary) *backtestSummaryOut {
	if s == nil {
		return nil
	}

	out := &backtestSummaryOut{
		StartCash: dollars(s.StartCash), Cash: dollars(s.Cash), EndEquity: dollars(s.EndEquity), PnL: dollars(s.PnL),
		Runs: s.Runs, Orders: s.Orders, Fills: s.Fills, Payouts: s.Payouts, Grain: int(s.Grain / time.Second),
		Stopped: s.Stopped, Flags: []backtestFlagOut{},
	}

	budget := flagsBudget

	for i, f := range s.Flags {
		flag := backtestFlagOut{Kind: f.Kind, Node: string(f.NodeID), Text: f.Text, Count: f.Count}

		data, err := json.Marshal(flag)
		if err != nil || len(data)+1 > budget {
			out.FlagsLeft = len(s.Flags) - i
			break
		}

		budget -= len(data) + 1
		out.Flags = append(out.Flags, flag)
	}

	return out
}

type backtestPnLOut struct {
	Total         string `json:"total" jsonschema:"its end equity less its starting cash"`
	Realized      string `json:"realized" jsonschema:"what sales and payouts made over what the shares sold cost"`
	Unrealized    string `json:"unrealized" jsonschema:"what the shares held at the end were worth then, at their last price known, over what they cost"`
	Fees          string `json:"fees" jsonschema:"every fee paid, in the costs and proceeds above"`
	ReturnPercent string `json:"returnPercent" jsonschema:"total over the starting cash, in percent"`
}

type backtestDrawdownOut struct {
	Dollars string     `json:"dollars"`
	Percent string     `json:"percent" jsonschema:"the deepest fall of its equity from a high, in percent of that high"`
	High    string     `json:"high"`
	Low     string     `json:"low"`
	Start   *time.Time `json:"start,omitempty" jsonschema:"when it was at the high; absent with no fall"`
	Bottom  *time.Time `json:"bottom,omitempty"`
	End     *time.Time `json:"end,omitempty" jsonschema:"when it got back to the high; absent if it never did"`
}

type backtestTradeStatsOut struct {
	Closed         int    `json:"closed"`
	Open           int    `json:"open" jsonschema:"trades still open at the end, counted apart"`
	Wins           int    `json:"wins"`
	Losses         int    `json:"losses"`
	WinRatePercent string `json:"winRatePercent" jsonschema:"wins over closed trades, in percent; one even is neither"`
	AvgWin         string `json:"avgWin"`
	AvgLoss        string `json:"avgLoss" jsonschema:"below zero"`
	OpenPnL        string `json:"openPnl" jsonschema:"the open trades' profit and loss at the end"`
}

type backtestExposureOut struct {
	Dollars string     `json:"dollars" jsonschema:"the most it held in open positions at once, at cost"`
	Percent string     `json:"percent" jsonschema:"of the starting cash"`
	At      *time.Time `json:"at,omitempty"`
}

type backtestRunCountsOut struct {
	Total     int `json:"total"`
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
	Cancelled int `json:"cancelled" jsonschema:"stopped: a Wait past the period's end, say"`
	Skipped   int `json:"skipped" jsonschema:"runs in which a node set to skip in backtests was skipped"`
}

// backtestHeadlineOut is what a backtest came to, in its key numbers.
type backtestHeadlineOut struct {
	PnL        backtestPnLOut        `json:"pnl"`
	Drawdown   backtestDrawdownOut   `json:"drawdown"`
	TradeStats backtestTradeStatsOut `json:"tradeStats"`
	Exposure   backtestExposureOut   `json:"exposure"`
	Runs       backtestRunCountsOut  `json:"runs"`
}

func headlineOf(r *domain.BacktestReport) backtestHeadlineOut {
	return backtestHeadlineOut{
		PnL: backtestPnLOut{
			Total: dollars(r.PnL.Total), Realized: dollars(r.PnL.Realized), Unrealized: dollars(r.PnL.Unrealized),
			Fees: dollars(r.PnL.Fees), ReturnPercent: r.PnL.Return.StringFixed(2),
		},
		Drawdown: backtestDrawdownOut{
			Dollars: dollars(r.Drawdown.Dollars), Percent: r.Drawdown.Percent.StringFixed(2), High: dollars(r.Drawdown.High),
			Low: dollars(r.Drawdown.Low), Start: optionalTime(r.Drawdown.Start), Bottom: optionalTime(r.Drawdown.Bottom),
			End: optionalTime(r.Drawdown.End),
		},
		TradeStats: backtestTradeStatsOut{
			Closed: r.TradeStats.Closed, Open: r.TradeStats.Open, Wins: r.TradeStats.Wins, Losses: r.TradeStats.Losses,
			WinRatePercent: r.TradeStats.WinRate.StringFixed(2), AvgWin: dollars(r.TradeStats.AvgWin),
			AvgLoss: dollars(r.TradeStats.AvgLoss), OpenPnL: dollars(r.TradeStats.OpenPnL),
		},
		Exposure: backtestExposureOut{
			Dollars: dollars(r.Exposure.Dollars), Percent: r.Exposure.Percent.StringFixed(2), At: optionalTime(r.Exposure.At),
		},
		Runs: backtestRunCountsOut{
			Total: r.Runs.Total, Succeeded: r.Runs.Succeeded, Failed: r.Runs.Failed, Cancelled: r.Runs.Cancelled,
			Skipped: r.Runs.Skipped,
		},
	}
}

type backtestSentOut struct {
	Node  string `json:"node"`
	Kind  string `json:"kind" jsonschema:"telegram, question, webhook, http, dataset or agentTask"`
	Count int    `json:"count"`
}

type backtestMarketOut struct {
	Market     string `json:"market"`
	Trades     int    `json:"trades"`
	Open       int    `json:"open" jsonschema:"of them, still open at the end"`
	Bought     string `json:"bought" jsonschema:"dollars spent on its shares, fees included"`
	Realized   string `json:"realized"`
	Unrealized string `json:"unrealized"`
	Fees       string `json:"fees"`
	PnL        string `json:"pnl"`
	// Untrusted is the market's question, as Polymarket has it.
	Untrusted Untrusted `json:"untrusted,omitempty" jsonschema:"question: the market's, as Polymarket has it now"`
}

type backtestTradeOut struct {
	Market   string     `json:"market"`
	TokenID  string     `json:"tokenId"`
	Opened   time.Time  `json:"opened"`
	Closed   *time.Time `json:"closed,omitempty"`
	ClosedBy string     `json:"closedBy,omitempty" jsonschema:"sale or payout; absent while open"`
	Open     bool       `json:"open"`
	Bought   string     `json:"bought" jsonschema:"shares"`
	Sold     string     `json:"sold" jsonschema:"shares, those paid out included"`
	Cost     string     `json:"cost" jsonschema:"what the shares bought cost, fees included"`
	Proceeds string     `json:"proceeds" jsonschema:"what sales and payouts brought, fees taken off"`
	Fees     string     `json:"fees"`
	Held     string     `json:"held" jsonschema:"shares still held at the end"`
	Value    string     `json:"value" jsonschema:"what they were worth then"`
	PnL      string     `json:"pnl" jsonschema:"proceeds less cost; for one still open, proceeds and value less cost"`
	// Untrusted are the market's question and the outcome's label.
	Untrusted Untrusted `json:"untrusted,omitempty" jsonschema:"question and outcome: the market's and the outcome's, as Polymarket has them now"`
}

type backtestResultsOut struct {
	backtestHeadlineOut

	Sent        []backtestSentOut   `json:"sent" jsonschema:"what its runs would have sent, counted by node and kind, the most first"`
	Markets     []backtestMarketOut `json:"markets" jsonschema:"its profit and loss by market, the largest gain or loss first: the first 10"`
	MarketsLeft int                 `json:"marketsLeft,omitempty" jsonschema:"more markets, not shown"`
	// Trades are a page of its trades.
	Trades      []backtestTradeOut `json:"trades" jsonschema:"a page of its trades, the first opened first: a trade is a position in one outcome, from the buy that opened it to the sale or payout that closed it"`
	TradesTotal int                `json:"tradesTotal" jsonschema:"how many trades the report keeps, at most 10,000"`
	Next        string             `json:"next,omitempty" jsonschema:"get_backtest's cursor for the next page of trades; absent at the end"`
}

type getBacktestIn struct {
	ID     string `json:"id" jsonschema:"the backtest's ID, as backtest_workflow or list_backtests gave it"`
	Wait   int    `json:"wait,omitempty" jsonschema:"seconds to wait for it to end before answering, at most 50; 0, or left out, answers at once"`
	Trades int    `json:"trades,omitempty" jsonschema:"how many of its trades to give: 10 unless said, at most 50"`
	Cursor string `json:"cursor,omitempty" jsonschema:"the next of the answer before, for its next page of trades"`
}

type getBacktestOut struct {
	backtestOut

	Summary *backtestSummaryOut `json:"summary,omitempty" jsonschema:"what it came to, so far while it runs, and its flags; absent before it starts"`
	Report  *backtestResultsOut `json:"report,omitempty" jsonschema:"what it came to, worked out once it ended; absent until then, and for one that never started"`
	Note    string              `json:"note,omitempty"`
	Notice  string              `json:"notice,omitempty"`
}

type startBacktestIn struct {
	ID      string `json:"id" jsonschema:"the workflow's ID: it is backtested as saved"`
	From    string `json:"from" jsonschema:"the period's start, included: a time such as 2026-06-01T00:00:00Z, or a date such as 2026-06-01 for its midnight UTC"`
	To      string `json:"to" jsonschema:"the period's end, not included, no later than now: a time or a date, as from"`
	Cash    string `json:"cash,omitempty" jsonschema:"what its paper account starts with, in dollars, such as 1000; left out, what a paper account starts with"`
	Version int    `json:"version,omitempty" jsonschema:"the version you read it at: refused if a change was saved since; left out, whichever is saved"`
}

type startedOut struct {
	backtestOut

	Next   string `json:"next" jsonschema:"what to call for it"`
	Notice string `json:"notice,omitempty"`
}

type backtestIDIn struct {
	ID string `json:"id" jsonschema:"the backtest's ID"`
}

type listBacktestsIn struct {
	Workflow string `json:"workflow,omitempty" jsonschema:"one workflow's ID, for its backtests alone"`
	page
}

type backtestListOut struct {
	Backtests []backtestOut `json:"backtests"`
	Next      string        `json:"next,omitempty" jsonschema:"the cursor for the page after; absent on the last"`
	Notice    string        `json:"notice,omitempty"`
}

type backtestRunsIn struct {
	ID      string `json:"id" jsonschema:"the backtest's ID"`
	Outcome string `json:"outcome,omitempty" jsonschema:"only those that ended so: succeeded, failed, cancelled; or skipped, those in which a node set to skip in backtests was skipped"`
	From    string `json:"from,omitempty" jsonschema:"only those that started at this simulated time or later: a time or a date, as backtest_workflow takes them"`
	To      string `json:"to,omitempty" jsonschema:"only those that started before this simulated time"`
	page
}

type backtestRunsOut struct {
	Workflow string             `json:"workflow" jsonschema:"the workflow's ID: get_execution takes it with a run's ID"`
	Runs     []executionSummary `json:"runs" jsonschema:"its runs, the latest in simulated time first, each started at its simulated time"`
	Next     string             `json:"next,omitempty" jsonschema:"the cursor for the page after; absent on the last"`
}

type compareIn struct {
	A string `json:"a" jsonschema:"a backtest's ID"`
	B string `json:"b" jsonschema:"the other's ID, compared against a"`
}

type flagCountOut struct {
	Kind  string `json:"kind"`
	Count int    `json:"count" jsonschema:"how many times flags of the kind happened"`
}

type comparedOut struct {
	backtestOut

	Grain   int                  `json:"grainSeconds,omitempty" jsonschema:"the step of the prices it went by"`
	Results *backtestHeadlineOut `json:"results,omitempty" jsonschema:"its key numbers; absent until it ended"`
	Flags   []flagCountOut       `json:"flags" jsonschema:"its flags, counted by kind: get_backtest says each"`
}

type differenceOut struct {
	Kind string `json:"kind" jsonschema:"workflow, version, period, length, cash or grain"`
	Text string `json:"text"`
}

type comparisonOut struct {
	A           comparedOut     `json:"a"`
	B           comparedOut     `json:"b"`
	Said        []string        `json:"said" jsonschema:"what they came to, side by side, and how far apart: b against a"`
	Differences []differenceOut `json:"differences" jsonschema:"what they differ in beside what they came to: two workflows or versions, periods, their lengths, starting cash, prices' grain"`
	Notice      string          `json:"notice,omitempty"`
}

type saveBacktestIn struct {
	ID    string `json:"id" jsonschema:"the backtest's ID; it must have ended"`
	Table string `json:"table" jsonschema:"trades, a row a trade; or equity, a row a point of its equity curve"`
	Name  string `json:"name" jsonschema:"the new dataset's name: lower-case letters, digits, - and _, up to 64"`
}

func (s *Server) addBacktestTools(srv *mcp.Server) {
	add(s, srv, Tool[startBacktestIn, startedOut]{
		Name: "backtest_workflow", Title: "Backtest a workflow", Scope: domain.ScopeBuild,
		Description: "Replay a saved workflow over a past period on a simulated clock, changing nothing real: its schedules " +
			"and market, wallet and order triggers fire as they would have, its nodes read data as it was then, its orders " +
			"fill on paper against past trades, and what it would send is kept, not sent. Test one item with test_workflow " +
			"first. It is queued and runs on the server in the background, one of the user's at a time, so this returns at " +
			"once with the backtest's ID and status: follow it with get_backtest, whose wait waits for its end. A node that " +
			"cannot see the past, such as an HTTP request, is refused by name unless its In backtests setting is live or " +
			"skip. The period ends by now, 90 days at the longest unless an admin set otherwise.",
		Handle: s.startBacktest,
	})

	add(s, srv, Tool[getBacktestIn, getBacktestOut]{
		Name: "get_backtest", Title: "Get a backtest", Scope: domain.ScopeRead, ReadOnly: true,
		Description: "One of the user's backtests: its status and progress, and what it came to so far with its flags, " +
			"where it could not be wholly true to the past. Once it ended, its report: profit and loss, drawdown, win " +
			"rate, the most held at once, runs by outcome, what it would have sent, its markets, and a page of its trades; " +
			"cursor pages the rest. wait waits up to 50 seconds for it to end; call again to wait more. Its runs are " +
			"get_backtest_runs'. The equity curve and every order come from the web report's CSVs, save_backtest_dataset " +
			"or the Python SDK.",
		Handle: s.getBacktest,
	})

	add(s, srv, Tool[listBacktestsIn, backtestListOut]{
		Name: "list_backtests", Title: "List backtests", Scope: domain.ScopeRead, ReadOnly: true,
		Description: "The user's backtests, of every workflow or one, newest first, a page at a time: each one's status, " +
			"workflow and version, period, starting cash and profit or loss.",
		Handle: s.listBacktests,
	})

	add(s, srv, Tool[backtestRunsIn, backtestRunsOut]{
		Name: "get_backtest_runs", Title: "List a backtest's runs", Scope: domain.ScopeRead, ReadOnly: true,
		Description: "A backtest's runs, the latest first, a page at a time, as list_executions gives executions: each " +
			"started at its simulated time. outcome, from and to narrow them. get_execution, with the workflow and a run's " +
			"ID, reads one: each node's status, its paper orders and what it would have sent.",
		Handle: s.getBacktestRuns,
	})

	add(s, srv, Tool[compareIn, comparisonOut]{
		Name: "compare_backtests", Title: "Compare two backtests", Scope: domain.ScopeRead, ReadOnly: true,
		Description: "Two of the user's backtests side by side, of one workflow or two: most often two versions of a " +
			"workflow over one period. Each one's key numbers and flags by kind; what they came to said, b against a; and " +
			"what else they differ in, such as their periods or starting cash, which make their dollars unlike.",
		Handle: s.compareBacktests,
	})

	add(s, srv, Tool[backtestIDIn, backtestOut]{
		Name: "cancel_backtest", Title: "Cancel a backtest", Scope: domain.ScopeBuild, Destructive: false,
		Description: "Cancel a backtest that waits or runs: one waiting never starts; one running stops where it is, " +
			"keeping what it came to so far, which get_backtest then gives. One that ended stays as it is.",
		Handle: s.cancelBacktest,
	})

	add(s, srv, Tool[saveBacktestIn, datasetOut]{
		Name: "save_backtest_dataset", Title: "Save a backtest as a dataset", Scope: domain.ScopeData, Destructive: false,
		Description: "Save an ended backtest's trades or equity curve as a new dataset of the user's, a row a trade or a " +
			"point, numbers as numbers: read_dataset_rows reads it, and so do notebooks. Within the limits datasets have, " +
			"where an admin lets the user use them.",
		Handle: s.saveBacktestDataset,
	})
}

func (s *Server) startBacktest(ctx context.Context, p auth.Principal, in startBacktestIn) (startedOut, error) {
	from, err := timeIn(in.From, "from")
	if err != nil {
		return startedOut{}, err
	}

	to, err := timeIn(in.To, "to")
	if err != nil {
		return startedOut{}, err
	}

	ask := backtests.Ask{From: from, To: to, Version: in.Version}

	if cash := strings.TrimSpace(in.Cash); cash != "" {
		if ask.Cash, err = decimal.NewFromString(cash); err != nil {
			return startedOut{}, invalid("cash is a number of dollars, such as 1000")
		}
	}

	b, err := s.backtests.Start(ctx, p, domain.WorkflowID(in.ID), ask)
	if err != nil {
		return startedOut{}, err
	}

	out := startedOut{
		backtestOut: backtestOf(b),
		Next: "Call get_backtest with this id, and wait, until it ends: then read its report and its flags, and " +
			"get_backtest_runs for its runs.",
	}

	if out.Untrusted != nil {
		out.Notice = Notice
	}

	return out, nil
}

// timeIn is a time an agent gave: RFC 3339, or a date for its midnight UTC; none for
// empty.
func timeIn(raw, name string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}

	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}

	if t, err := time.Parse(time.DateOnly, raw); err == nil {
		return t, nil
	}

	return time.Time{}, invalid(name + " is a time such as 2026-06-01T00:00:00Z, or a date such as 2026-06-01")
}

func (s *Server) getBacktest(ctx context.Context, p auth.Principal, in getBacktestIn) (getBacktestOut, error) {
	wait := time.Duration(min(max(in.Wait, 0), maxBacktestWait)) * time.Second

	b, err := s.settled(ctx, p, domain.BacktestID(in.ID), wait)
	if err != nil {
		return getBacktestOut{}, err
	}

	r, err := s.backtests.Report(ctx, p, b.WorkflowID, b.ID)
	if err != nil {
		return getBacktestOut{}, err
	}

	out := getBacktestOut{backtestOut: backtestOf(r.Backtest), Summary: backtestSummaryOf(r.Backtest.Summary)}

	switch {
	case r.Report != nil:
		out.Report, out.Notice = resultsOf(r.Report), Notice
	case !r.Backtest.Status.Ended():
		out.Note = "It has not ended: call get_backtest again, with wait, for its report."
	}

	if out.Untrusted != nil {
		out.Notice = Notice
	}

	if out.Report != nil {
		// Its trades take the room the rest of the answer leaves.
		rest, err := json.Marshal(out)
		if err != nil {
			return getBacktestOut{}, err
		}

		pageTrades(out.Report, r.Report.Trades, in, answerBudget-len(rest))
	}

	return out, nil
}

// settled is the user's backtest once it ended, or as it stands once wait is up.
func (s *Server) settled(ctx context.Context, p auth.Principal, id domain.BacktestID, wait time.Duration) (domain.Backtest, error) {
	b, err := s.backtests.Find(ctx, p, id)
	deadline := time.Now().Add(wait)

	for err == nil && !b.Status.Ended() {
		left := time.Until(deadline)
		if left <= 0 {
			break
		}

		select {
		case <-ctx.Done():
			return b, nil
		case <-time.After(min(backtestPoll, left)):
		}

		b, err = s.backtests.Find(ctx, p, id)
	}

	return b, err
}

// resultsOf is a report's key numbers, its counts and its first markets: its trades come
// apart, a page at a time.
func resultsOf(r *domain.BacktestReport) *backtestResultsOut {
	out := &backtestResultsOut{
		backtestHeadlineOut: headlineOf(r), Sent: make([]backtestSentOut, len(r.Sent)), Markets: []backtestMarketOut{},
		Trades: []backtestTradeOut{}, TradesTotal: len(r.Trades),
	}

	for i, sent := range r.Sent {
		out.Sent[i] = backtestSentOut{Node: string(sent.NodeID), Kind: sent.Kind, Count: sent.Count}
	}

	for i, m := range r.Markets {
		if i == marketsShown {
			out.MarketsLeft = len(r.Markets) - i
			break
		}

		out.Markets = append(out.Markets, backtestMarketOut{
			Market: string(m.MarketID), Trades: m.Trades, Open: m.Open, Bought: dollars(m.Bought), Realized: dollars(m.Realized),
			Unrealized: dollars(m.Unrealized), Fees: dollars(m.Fees), PnL: dollars(m.PnL),
			Untrusted: worded(Untrusted{"question": m.Question}),
		})
	}

	return out
}

// pageTrades puts the page of trades in asks for in out, as many as fit in budget bytes of
// JSON, one at least, and the cursor for the rest.
func pageTrades(out *backtestResultsOut, trades []domain.BacktestTrade, in getBacktestIn, budget int) {
	limit := in.Trades
	if limit <= 0 {
		limit = tradesPage
	}

	limit = min(limit, tradesMost)

	for i := (page{Cursor: in.Cursor}).offset(); i < len(trades); i++ {
		if len(out.Trades) == limit {
			out.Next = strconv.Itoa(i)
			return
		}

		t := backtestTradeOf(trades[i])

		data, err := json.Marshal(t)
		if err != nil || len(data)+1 > budget && len(out.Trades) > 0 {
			out.Next = strconv.Itoa(i)
			return
		}

		budget -= len(data) + 1
		out.Trades = append(out.Trades, t)
	}
}

func backtestTradeOf(t domain.BacktestTrade) backtestTradeOut {
	return backtestTradeOut{
		Market: string(t.MarketID), TokenID: string(t.TokenID), Opened: t.Opened, Closed: optionalTime(t.Closed),
		ClosedBy: t.ClosedBy, Open: t.Open(), Bought: t.Bought.String(), Sold: t.Sold.String(), Cost: dollars(t.Cost),
		Proceeds: dollars(t.Proceeds), Fees: dollars(t.Fees), Held: t.Held.String(), Value: dollars(t.Value),
		PnL: dollars(t.PnL), Untrusted: worded(Untrusted{"question": t.Question, "outcome": t.Outcome}),
	}
}

func (s *Server) listBacktests(ctx context.Context, p auth.Principal, in listBacktestsIn) (backtestListOut, error) {
	var (
		got ports.Page[domain.Backtest]
		err error
	)

	if in.Workflow != "" {
		got, err = s.backtests.List(ctx, p, domain.WorkflowID(in.Workflow), in.filter())
	} else {
		got, err = s.backtests.Mine(ctx, p, in.filter())
	}

	if err != nil {
		return backtestListOut{}, err
	}

	out := backtestListOut{Backtests: make([]backtestOut, len(got.Items)), Next: got.NextCursor}

	for i, b := range got.Items {
		out.Backtests[i] = backtestOf(b)
		if out.Backtests[i].Untrusted != nil {
			out.Notice = Notice
		}
	}

	return out, nil
}

func (s *Server) getBacktestRuns(ctx context.Context, p auth.Principal, in backtestRunsIn) (backtestRunsOut, error) {
	q := backtests.RunQuery{PageFilter: in.filter(), Outcome: in.Outcome}

	var err error

	if q.From, err = timeIn(in.From, "from"); err != nil {
		return backtestRunsOut{}, err
	}

	if q.To, err = timeIn(in.To, "to"); err != nil {
		return backtestRunsOut{}, err
	}

	b, err := s.backtests.Find(ctx, p, domain.BacktestID(in.ID))
	if err != nil {
		return backtestRunsOut{}, err
	}

	got, err := s.backtests.Runs(ctx, p, b.WorkflowID, b.ID, q)
	if err != nil {
		return backtestRunsOut{}, err
	}

	out := backtestRunsOut{Workflow: string(b.WorkflowID), Runs: make([]executionSummary, len(got.Items)), Next: got.NextCursor}
	for i, e := range got.Items {
		out.Runs[i] = executionSummaryOf(e)
	}

	return out, nil
}

func (s *Server) cancelBacktest(ctx context.Context, p auth.Principal, in backtestIDIn) (backtestOut, error) {
	b, err := s.backtests.Find(ctx, p, domain.BacktestID(in.ID))
	if err != nil {
		return backtestOut{}, err
	}

	if b, err = s.backtests.Cancel(ctx, p, b.WorkflowID, b.ID); err != nil {
		return backtestOut{}, err
	}

	return backtestOf(b), nil
}

func (s *Server) saveBacktestDataset(ctx context.Context, p auth.Principal, in saveBacktestIn) (datasetOut, error) {
	b, err := s.backtests.Find(ctx, p, domain.BacktestID(in.ID))
	if err != nil {
		return datasetOut{}, err
	}

	d, err := s.backtests.SaveAsDataset(ctx, p, b.WorkflowID, b.ID, in.Table, in.Name)
	if err != nil {
		return datasetOut{}, err
	}

	return toDatasetOut(d), nil
}

func (s *Server) compareBacktests(ctx context.Context, p auth.Principal, in compareIn) (comparisonOut, error) {
	if in.A == "" || in.B == "" {
		return comparisonOut{}, invalid("give two backtests, as a and b")
	}

	cmp, err := s.backtests.Compare(ctx, p, domain.BacktestID(in.A), domain.BacktestID(in.B))
	if err != nil {
		return comparisonOut{}, err
	}

	out := comparisonOut{
		A: comparedOf(cmp.A), B: comparedOf(cmp.B), Said: sideBySide(cmp.A, cmp.B),
		Differences: make([]differenceOut, len(cmp.Differences)),
	}

	borrowed := cmp.A.Backtest.Workflow.Borrowed.Name || cmp.B.Backtest.Workflow.Borrowed.Name

	for i, d := range cmp.Differences {
		out.Differences[i] = differenceOut{Kind: d.Kind, Text: d.Text}

		// Its text names the workflows: another user's name stays under untrusted.
		if d.Kind == backtests.DiffWorkflow && borrowed {
			out.Differences[i].Text = "They replay two workflows."
		}
	}

	if out.A.Untrusted != nil || out.B.Untrusted != nil {
		out.Notice = Notice
	}

	return out, nil
}

func comparedOf(r backtests.Report) comparedOut {
	out := comparedOut{backtestOut: backtestOf(r.Backtest), Flags: []flagCountOut{}}

	if s := r.Backtest.Summary; s != nil {
		out.Grain = int(s.Grain / time.Second)

		for _, f := range s.Flags {
			i := len(out.Flags)

			for j, c := range out.Flags {
				if c.Kind == f.Kind {
					i = j
				}
			}

			if i == len(out.Flags) {
				out.Flags = append(out.Flags, flagCountOut{Kind: f.Kind})
			}

			out.Flags[i].Count += f.Count
		}
	}

	if r.Report != nil {
		h := headlineOf(r.Report)
		out.Results = &h
	}

	return out
}

// sideBySide says what two backtests came to, b against a.
func sideBySide(a, b backtests.Report) []string {
	switch {
	case a.Report == nil && b.Report == nil:
		return []string{"Neither has ended: compare them once both have."}
	case a.Report == nil:
		return []string{"a is " + string(a.Backtest.Status) + ", not ended: compare them once both have."}
	case b.Report == nil:
		return []string{"b is " + string(b.Backtest.Status) + ", not ended: compare them once both have."}
	}

	ra, rb := a.Report, b.Report

	out := []string{
		"Profit and loss: a $" + dollars(ra.PnL.Total) + ", b $" + dollars(rb.PnL.Total) + "; " +
			apart("b made $", dollars(rb.PnL.Total.Sub(ra.PnL.Total).Abs()), rb.PnL.Total.Cmp(ra.PnL.Total), "more", "less"),
		"Return: a " + ra.PnL.Return.StringFixed(2) + "%, b " + rb.PnL.Return.StringFixed(2) + "%; " +
			apart("b's is ", rb.PnL.Return.Sub(ra.PnL.Return).Abs().StringFixed(2)+" points", rb.PnL.Return.Cmp(ra.PnL.Return),
				"higher", "lower"),
		"Deepest drawdown: a " + ra.Drawdown.Percent.StringFixed(2) + "%, b " + rb.Drawdown.Percent.StringFixed(2) + "%; " +
			apart("b's is ", rb.Drawdown.Percent.Sub(ra.Drawdown.Percent).Abs().StringFixed(2)+" points",
				rb.Drawdown.Percent.Cmp(ra.Drawdown.Percent), "deeper", "shallower"),
		"Win rate: a " + ra.TradeStats.WinRate.StringFixed(2) + "% of " + strconv.Itoa(ra.TradeStats.Closed) +
			" closed trades, b " + rb.TradeStats.WinRate.StringFixed(2) + "% of " + strconv.Itoa(rb.TradeStats.Closed) + ".",
		"Fees: a $" + dollars(ra.PnL.Fees) + ", b $" + dollars(rb.PnL.Fees) + ". Most held at once: a $" +
			dollars(ra.Exposure.Dollars) + ", b $" + dollars(rb.Exposure.Dollars) + ".",
		"Runs: a " + strconv.Itoa(ra.Runs.Total) + ", " + strconv.Itoa(ra.Runs.Failed) + " failed; b " +
			strconv.Itoa(rb.Runs.Total) + ", " + strconv.Itoa(rb.Runs.Failed) + " failed.",
	}

	for i, x := range []backtests.Report{a, b} {
		if x.Backtest.Status != domain.BacktestSucceeded {
			out = append(out, []string{"a", "b"}[i]+" "+string(x.Backtest.Status)+": its numbers are of the part it replayed.")
		}
	}

	return out
}

// apart says how far b is from a: so much more or less, or the same.
func apart(lead, by string, cmp int, more, less string) string {
	switch {
	case cmp > 0:
		return lead + by + " " + more + "."
	case cmp < 0:
		return lead + by + " " + less + "."
	}

	return "the same."
}
