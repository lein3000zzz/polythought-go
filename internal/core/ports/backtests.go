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
	// BacktestsIn are every backtest in one of the statuses, the oldest first.
	BacktestsIn(ctx context.Context, statuses ...domain.BacktestStatus) ([]domain.Backtest, error)
	// SaveBacktest keeps how a backtest stands: its status, progress, summary, error and
	// times. Its workflow, period and cash never change.
	SaveBacktest(ctx context.Context, b domain.Backtest) error
	// AddEquity keeps more of a backtest's equity points.
	AddEquity(ctx context.Context, id domain.BacktestID, points []domain.EquityPoint) error
	// Equity are a backtest's equity points, the oldest first.
	Equity(ctx context.Context, id domain.BacktestID) ([]domain.EquityPoint, error)
	// DeleteBacktestsBefore deletes the backtests that ended before then, their runs and
	// equity with them, and says how many.
	DeleteBacktestsBefore(ctx context.Context, before time.Time) (int64, error)
}

// BacktestRuns are a backtest's runs, kept as executions of its own.
type BacktestRuns interface {
	// BacktestRuns are its runs, the newest first.
	BacktestRuns(ctx context.Context, workflow domain.WorkflowID, backtest domain.BacktestID, f PageFilter) (Page[domain.Execution], error)
}
