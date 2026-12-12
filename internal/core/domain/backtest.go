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
