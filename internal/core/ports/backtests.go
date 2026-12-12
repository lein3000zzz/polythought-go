package ports

import (
	"context"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// BacktestRepository keeps backtests, what they came to, and their equity as they went.
// Their runs are executions, each marked as the backtest's, deleted with it.
type BacktestRepository interface {
	CreateBacktest(ctx context.Context, b domain.Backtest) error
	// Backtest is one by its ID, whoever's; domain.ErrNotFound for none.
	Backtest(ctx context.Context, id domain.BacktestID) (domain.Backtest, error)
	// Backtests are a workflow's, the newest first.
	Backtests(ctx context.Context, workflow domain.WorkflowID, f PageFilter) (Page[domain.Backtest], error)
	// OwnerBacktests are a user's, of every workflow of theirs, the newest first.
	OwnerBacktests(ctx context.Context, owner domain.UserID, f PageFilter) (Page[domain.Backtest], error)
	// BacktestsIn are every backtest in one of the statuses, the oldest first.
	BacktestsIn(ctx context.Context, statuses ...domain.BacktestStatus) ([]domain.Backtest, error)
	// SaveBacktest keeps how a backtest stands: its status, progress, summary, error and
	// times. Its workflow, period and cash never change.
	SaveBacktest(ctx context.Context, b domain.Backtest) error
	// AddEquity keeps more of a backtest's equity points.
	AddEquity(ctx context.Context, id domain.BacktestID, points []domain.EquityPoint) error
	// Equity are a backtest's equity points, the oldest first.
	Equity(ctx context.Context, id domain.BacktestID) ([]domain.EquityPoint, error)
	// SaveReport keeps a backtest's report, and its orders as they ended, for download.
	SaveReport(ctx context.Context, id domain.BacktestID, r domain.BacktestReport, orders []domain.PlacedOrder) error
	// Report is a backtest's report; nil before it has one.
	Report(ctx context.Context, id domain.BacktestID) (*domain.BacktestReport, error)
	// ReportOrders are a backtest's orders as they ended, the oldest first.
	ReportOrders(ctx context.Context, id domain.BacktestID) ([]domain.PlacedOrder, error)
	// DeleteBacktestsBefore deletes the backtests that ended before then, their runs and
	// equity with them, and says how many.
	DeleteBacktestsBefore(ctx context.Context, before time.Time) (int64, error)
}

// BacktestRuns are a backtest's runs, kept as executions of its own.
type BacktestRuns interface {
	// BacktestRuns are its runs that f keeps, the newest first.
	BacktestRuns(ctx context.Context, workflow domain.WorkflowID, backtest domain.BacktestID, f RunFilter) (Page[domain.Execution], error)
	// BacktestSent is what its runs would have sent that f keeps, the oldest first.
	BacktestSent(ctx context.Context, workflow domain.WorkflowID, backtest domain.BacktestID, f SentFilter) (Page[SentRow], error)
}

// RunFilter narrows a backtest's runs.
type RunFilter struct {
	PageFilter
	Status domain.ExecutionStatus // empty: every status
	// Skipped keeps the runs in which one of these nodes, which the backtest skips, was
	// skipped; empty: every run.
	Skipped []domain.NodeID
	// From and To bound the runs' simulated start: From included, To not; zero for no
	// bound.
	From, To time.Time
}

// SentFilter narrows what a backtest's runs would have sent.
type SentFilter struct {
	PageFilter
	NodeID domain.NodeID // empty: every node
	Kind   string        // empty: every kind
}

// SentRow is something a backtest's run would have sent, with the values of the personal
// settings the run had, to hide from those who may not see them.
type SentRow struct {
	domain.BacktestSent
	Personal []string
}
