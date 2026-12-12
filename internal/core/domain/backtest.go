package domain

import (
	"errors"
	"time"

	"github.com/shopspring/decimal"
)

type BacktestID string

// BacktestStatus is how far a backtest has come.
type BacktestStatus string

const (
	BacktestQueued    BacktestStatus = "queued"    // waiting for its turn
	BacktestRunning   BacktestStatus = "running"   // replaying its period now
	BacktestSucceeded BacktestStatus = "succeeded" // done: its summary is the whole period's, or up to its cap
	BacktestFailed    BacktestStatus = "failed"    // it could not go on: Error says why
	BacktestCancelled BacktestStatus = "cancelled" // cancelled by its owner, or by the server stopping
)

// Ended says the backtest will not change again.
func (s BacktestStatus) Ended() bool {
	return s == BacktestSucceeded || s == BacktestFailed || s == BacktestCancelled
}

// Backtest replays one workflow, as saved at a version, over a past period on a simulated
// clock: its triggers fire as they would have, its nodes read data as it was then, its
// orders fill on paper against history, and nothing reaches the outside. Its runs are
// executions of its own, kept apart from the workflow's and deleted with it.
type Backtest struct {
	ID         BacktestID
	WorkflowID WorkflowID
	OwnerID    UserID
	// Workflow is the workflow as saved when the backtest was asked for, at its Version:
	// what it replays, whatever changes later.
	Workflow Workflow
	// From and To are the period it replays, From included and To not.
	From, To time.Time
	// Cash is what its paper account starts with.
	Cash   decimal.Decimal
	Status BacktestStatus
	// Error is why it failed, or what stopped it.
	Error      string
	CreatedAt  time.Time
	StartedAt  time.Time // zero while queued
	FinishedAt time.Time // zero until it ended
	Progress   BacktestProgress
	// Summary is what it came to, so far while it runs; nil before it starts.
	Summary *BacktestSummary
}

// BacktestProgress is how far a running backtest has come through its period.
type BacktestProgress struct {
	At   time.Time // the simulated time reached
	Runs int
}

// BacktestSummary is what a backtest came to: its money, its runs and orders, the prices it
// went by, and where it could not be wholly true to the past.
type BacktestSummary struct {
	StartCash decimal.Decimal
	Cash      decimal.Decimal // at the end
	// EndEquity is its cash and its open positions, each at its last price known at the end.
	EndEquity decimal.Decimal
	PnL       decimal.Decimal
	Runs      int
	Orders    int // placed, refused ones included
	Fills     int
	Payouts   int // holdings paid out as their markets resolved
	// Grain is the finest step of the prices kept for its period, which it went by. A price
	// counts only once its bucket ended, so its prices lag by up to one bucket.
	Grain time.Duration
	// Stopped says why it ended before its period did, if it did: its runs reached the
	// most a backtest may have, say.
	Stopped string
	Flags   []BacktestFlag
}

// What a backtest flags: where it could not be wholly true to the past.
const (
	FlagLookahead     = "lookahead"     // something read as it is now, not as it was then
	FlagLive          = "live"          // a node ran live, as set to: it sees today
	FlagSkipped       = "skipped"       // a node was skipped, as set to
	FlagAssumedFill   = "assumedFill"   // filled at the historical price plus the assumed spread
	FlagRecordedFill  = "recordedFill"  // filled against a recorded best bid or ask
	FlagNoTrades      = "noTrades"      // no past trades to fill against
	FlagQueue         = "queue"         // a resting order with no recorded depth: filled only by trades through its price
	FlagCopySizing    = "copySizing"    // a trader's portfolio value, as it is now, held for the whole backtest
	FlagDropped       = "dropped"       // a schedule's time passed over, as a run was still going
	FlagAssumedBook   = "assumedBook"   // a book made of the historical price and the assumed spread
	FlagReconstructed = "reconstructed" // a trader's positions rebuilt from their trades up to then
	FlagWeather       = "weather"       // the weather as it was, read with a limit: an earlier forecast run, a station's gap
	FlagNote          = "note"          // something else to know
)

// BacktestFlag is something a backtest did otherwise than the past would have: at a node,
// or of the whole, so many times.
type BacktestFlag struct {
	Kind   string
	NodeID NodeID // empty for the whole backtest
	Text   string
	Count  int
}

// EquityPoint is what a backtest's account was worth at a simulated time: its cash, and
// its cash and open positions at their prices then.
type EquityPoint struct {
	At     time.Time
	Cash   decimal.Decimal
	Equity decimal.Decimal
}

var (
	// ErrBacktestsOff means an admin has turned backtests off.
	ErrBacktestsOff = errors.New("backtests are off on this server: an admin can turn them on under Config, Backtests")
	// ErrNotBacktestable means a workflow cannot be backtested as it is: the error says why.
	ErrNotBacktestable = errors.New("it cannot be backtested")
)

// BacktestReport is what a backtest came to, worked out once it ended: its profit and loss,
// its worst drawdown, its trades, its markets, the most it held at once, its runs, and what
// it would have sent. Its equity curve is kept apart, as its points.
type BacktestReport struct {
	PnL      BacktestPnL
	Drawdown Drawdown
	// Trades are its positions, each opened and then closed by sales or a payout, the
	// first opened first: at most MaxReportTrades, TradeStats counting every one.
	Trades     []BacktestTrade
	TradeStats TradeStats
	// Markets are its profit and loss by market, the largest gain or loss first.
	Markets  []MarketResult
	Exposure Exposure
	Runs     RunTally
	// Sent is what its runs would have sent, counted by node and kind.
	Sent []SentTally
	// OrdersKept is how many of its orders are kept for download, at most MaxReportOrders.
	OrdersKept int
}

// MaxReportTrades and MaxReportOrders are the most trades and orders a report keeps.
const (
	MaxReportTrades = 10000
	MaxReportOrders = 20000
)

// BacktestPnL is a backtest's profit and loss at its end, split into what its sales and
// payouts made and what its open positions were worth then.
type BacktestPnL struct {
	Total decimal.Decimal // end equity less start cash
	// Realized is what sales and payouts made over what the shares sold cost.
	Realized decimal.Decimal
	// Unrealized is what the shares still held were worth at the end, at their last price
	// known then, over what they cost.
	Unrealized decimal.Decimal
	Fees       decimal.Decimal // every fee paid, in the costs and proceeds above
	// Return is Total over the start cash, in percent.
	Return decimal.Decimal
}

// Drawdown is the deepest fall of a backtest's equity from a high: from Start, the high,
// down to Bottom, and back up to the high at End, zero if it never got back.
type Drawdown struct {
	Dollars decimal.Decimal
	Percent decimal.Decimal // of the high, 0 to 100
	High    decimal.Decimal
	Low     decimal.Decimal
	Start   time.Time
	Bottom  time.Time
	End     time.Time
}

// How a trade was closed.
const (
	ClosedBySale   = "sale"
	ClosedByPayout = "payout"
)

// BacktestTrade is a position in one outcome of a market, from the buy that opened it to
// the sale or payout that closed it: every buy and sale between is part of it.
type BacktestTrade struct {
	MarketID MarketID
	TokenID  TokenID
	// Question and Outcome are the market's and the outcome's, as Polymarket has them
	// now; empty where not known.
	Question string
	Outcome  string
	Opened   time.Time
	Closed   time.Time       // zero while it is open
	ClosedBy string          // sale or payout; empty while it is open
	Bought   decimal.Decimal // shares
	Sold     decimal.Decimal // shares, those paid out included
	Cost     decimal.Decimal // what the shares bought cost, fees included
	Proceeds decimal.Decimal // what sales and payouts brought, fees taken off
	Fees     decimal.Decimal
	// Held and Value are the shares still held at the end, and what they were worth then;
	// zero once it is closed.
	Held  decimal.Decimal
	Value decimal.Decimal
	// PnL is Proceeds less Cost once it is closed; while open, what its sales made and
	// what its shares held were worth at the end, over what they cost.
	PnL decimal.Decimal
}

// Open says the trade was still open at the end.
func (t BacktestTrade) Open() bool { return t.Closed.IsZero() }

// TradeStats count a backtest's trades: those closed, won and lost, and those still open.
type TradeStats struct {
	Closed int
	Open   int
	Wins   int // closed with a gain
	Losses int // closed with a loss
	// WinRate is Wins over Closed, in percent; zero with none closed.
	WinRate decimal.Decimal
	AvgWin  decimal.Decimal // a win's average gain
	AvgLoss decimal.Decimal // a loss's average loss, below zero
	// OpenPnL is the open trades' profit and loss at the end.
	OpenPnL decimal.Decimal
}

// MarketResult is a backtest's profit and loss in one market.
type MarketResult struct {
	MarketID   MarketID
	Question   string
	Trades     int
	Open       int
	Bought     decimal.Decimal // dollars spent on its shares, fees included
	Realized   decimal.Decimal
	Unrealized decimal.Decimal
	Fees       decimal.Decimal
	PnL        decimal.Decimal
}

// Exposure is the most a backtest had in open positions at once, at what they cost.
type Exposure struct {
	Dollars decimal.Decimal
	Percent decimal.Decimal // of the start cash
	At      time.Time
}

// RunTally counts a backtest's runs by how they ended.
type RunTally struct {
	Total     int
	Succeeded int
	Failed    int
	Cancelled int // stopped: a Wait went past the period's end, say
	// Skipped are the runs that reached a node set to skip in backtests; SkippedNodes the
	// times such a node was skipped.
	Skipped      int
	SkippedNodes int
}

// SentTally is how many things of a kind a node of a backtest would have sent.
type SentTally struct {
	NodeID NodeID
	Kind   string
	Count  int
}

// BacktestSent is something a backtest's run would have sent, with the run it is on.
type BacktestSent struct {
	Run  ExecutionID
	Sent Sent
}
