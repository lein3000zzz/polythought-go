package backtests

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/datasets"
)

// DatasetMaker makes users' datasets, as the datasets service does: within its limits, and
// only for those an admin lets use datasets.
type DatasetMaker interface {
	Create(ctx context.Context, owner domain.UserID, spec datasets.Spec) (domain.Dataset, error)
	AppendTo(ctx context.Context, d domain.Dataset, raw []json.RawMessage) (domain.Dataset, error)
	Delete(ctx context.Context, owner domain.UserID, name string) error
	Limits() datasets.Limits
}

// Report is a backtest with what it came to: its report once it ended, and its equity
// curve so far.
type Report struct {
	Backtest domain.Backtest
	// Report is nil until it ended, or for one that never started.
	Report *domain.BacktestReport
	Equity []domain.EquityPoint
}

// Report is one of the workflow's backtests with its report and equity curve.
func (s *Service) Report(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID) (Report, error) {
	b, err := s.owned(ctx, p, wf, id)
	if err != nil {
		return Report{}, err
	}

	return s.reportOf(ctx, b)
}

func (s *Service) reportOf(ctx context.Context, b domain.Backtest) (Report, error) {
	r, err := s.deps.Repo.Report(ctx, b.ID)
	if err != nil {
		return Report{}, err
	}

	points, err := s.deps.Repo.Equity(ctx, b.ID)
	if err != nil {
		return Report{}, err
	}

	return Report{Backtest: b, Report: r, Equity: points}, nil
}

// Mine are the user's backtests, of every workflow of theirs, the newest first.
func (s *Service) Mine(ctx context.Context, p auth.Principal, f ports.PageFilter) (ports.Page[domain.Backtest], error) {
	return s.deps.Repo.OwnerBacktests(ctx, p.User.ID, f)
}

// How a backtest's run may have ended, to list those runs.
const (
	OutcomeSucceeded = "succeeded"
	OutcomeFailed    = "failed"
	OutcomeCancelled = "cancelled"
	// OutcomeSkipped are the runs in which a node set to skip in backtests was skipped.
	OutcomeSkipped = "skipped"
)

// RunQuery narrows a backtest's runs: to one outcome, and to a span of simulated time.
type RunQuery struct {
	ports.PageFilter
	Outcome string // empty: every run
	// From and To bound the runs' simulated start: From included, To not; zero for none.
	From, To time.Time
}

// Runs are a backtest's runs that q keeps, the newest first, as executions.
func (s *Service) Runs(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID, q RunQuery) (ports.Page[domain.Execution], error) {
	b, err := s.owned(ctx, p, wf, id)
	if err != nil {
		return ports.Page[domain.Execution]{}, err
	}

	f := ports.RunFilter{PageFilter: q.PageFilter, From: q.From, To: q.To}

	switch q.Outcome {
	case "":
	case OutcomeSucceeded, OutcomeFailed, OutcomeCancelled:
		f.Status = domain.ExecutionStatus(q.Outcome)
	case OutcomeSkipped:
		if f.Skipped = skippedNodes(b.Workflow); len(f.Skipped) == 0 {
			return ports.Page[domain.Execution]{Items: []domain.Execution{}}, nil
		}
	default:
		return ports.Page[domain.Execution]{}, fmt.Errorf("%w: outcome is succeeded, failed, cancelled or skipped",
			domain.ErrInvalidInput)
	}

	page, err := s.deps.Runs.BacktestRuns(ctx, wf, id, f)
	for i, e := range page.Items {
		page.Items[i] = s.deps.Workflows.ForCaller(p, e)
	}

	return page, err
}

// Sent is what a backtest's runs would have sent that f keeps, the oldest first, the
// personal values in it hidden from those who may not see them.
func (s *Service) Sent(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID, f ports.SentFilter) (ports.Page[domain.BacktestSent], error) {
	if _, err := s.owned(ctx, p, wf, id); err != nil {
		return ports.Page[domain.BacktestSent]{}, err
	}

	page, err := s.deps.Runs.BacktestSent(ctx, wf, id, f)
	if err != nil {
		return ports.Page[domain.BacktestSent]{}, err
	}

	out := ports.Page[domain.BacktestSent]{Items: make([]domain.BacktestSent, len(page.Items)), NextCursor: page.NextCursor}

	for i, row := range page.Items {
		// Hidden as the run's record is.
		e := s.deps.Workflows.ForCaller(p, domain.Execution{
			ID: row.Run, WorkflowID: wf, Test: &domain.TestRun{Sent: []domain.Sent{row.Sent}, Personal: row.Personal, Backtest: id},
		})

		out.Items[i] = domain.BacktestSent{Run: row.Run, Sent: row.Sent}
		if e.Test != nil && len(e.Test.Sent) == 1 {
			out.Items[i].Sent = e.Test.Sent[0]
		}
	}

	return out, nil
}

// Export is one of a backtest's tables: its trades or orders once it ended, or its equity
// curve so far.
func (s *Service) Export(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID, table string) (Table, error) {
	b, err := s.owned(ctx, p, wf, id)
	if err != nil {
		return Table{}, err
	}

	return s.table(ctx, b, table)
}

func (s *Service) table(ctx context.Context, b domain.Backtest, table string) (Table, error) {
	switch table {
	case TableEquity:
		points, err := s.deps.Repo.Equity(ctx, b.ID)
		if err != nil {
			return Table{}, err
		}

		return equityTable(points, b.Cash), nil
	case TableTrades, TableOrders:
	default:
		return Table{}, fmt.Errorf("%w: a backtest's tables are trades, equity and orders", domain.ErrInvalidInput)
	}

	r, err := s.deps.Repo.Report(ctx, b.ID)
	if err != nil {
		return Table{}, err
	}

	if r == nil {
		return Table{}, fmt.Errorf("%w: its %s are known once it ended", domain.ErrConflict, table)
	}

	if table == TableTrades {
		return tradeTable(r.Trades), nil
	}

	orders, err := s.deps.Repo.ReportOrders(ctx, b.ID)
	if err != nil {
		return Table{}, err
	}

	return orderTable(orders, r.Trades), nil
}

// appendChunk is how many rows go to a dataset at once.
const appendChunk = 1000

// SaveAsDataset saves a backtest's trades or equity curve as a new dataset of the user's,
// named name: within the limits datasets have, and only where an admin lets the user use
// them. A dataset the rows did not all go into is deleted.
func (s *Service) SaveAsDataset(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID, table, name string) (domain.Dataset, error) {
	if s.deps.MakeDatasets == nil {
		return domain.Dataset{}, domain.ErrDataOff
	}

	if table != TableTrades && table != TableEquity {
		return domain.Dataset{}, fmt.Errorf("%w: a dataset can be made of a backtest's trades or its equity curve",
			domain.ErrInvalidInput)
	}

	b, err := s.owned(ctx, p, wf, id)
	if err != nil {
		return domain.Dataset{}, err
	}

	if !b.Status.Ended() {
		return domain.Dataset{}, fmt.Errorf("%w: wait for the backtest to end", domain.ErrConflict)
	}

	t, err := s.table(ctx, b, table)
	if err != nil {
		return domain.Dataset{}, err
	}

	rows, err := rowsOf(t)
	if err != nil {
		return domain.Dataset{}, err
	}

	if len(rows) == 0 {
		return domain.Dataset{}, fmt.Errorf("%w: the backtest has no %s", domain.ErrInvalidInput, table)
	}

	if most := s.deps.MakeDatasets.Limits().Rows; len(rows) > most {
		return domain.Dataset{}, fmt.Errorf("%w: its %s are %d rows, more than the %d a dataset may have",
			domain.ErrDatasetFull, table, len(rows), most)
	}

	d, err := s.deps.MakeDatasets.Create(ctx, p.User.ID, datasets.Spec{Name: name})
	if err != nil {
		return domain.Dataset{}, err
	}

	for start := 0; start < len(rows); start += appendChunk {
		if d, err = s.deps.MakeDatasets.AppendTo(ctx, d, rows[start:min(start+appendChunk, len(rows))]); err != nil {
			if derr := s.deps.MakeDatasets.Delete(context.WithoutCancel(ctx), p.User.ID, name); derr != nil {
				s.log.Warn(ctx, "Dataset left half made", "dataset", name, logging.Err(derr))
			}

			return domain.Dataset{}, err
		}
	}

	s.log.Info(ctx, "Backtest saved as a dataset", "backtest_id", id, "table", table, "dataset", name, "rows", len(rows))

	return d, nil
}

// Compare is two of the user's backtests side by side, of one workflow or two: each with
// its report and equity curve, and what they differ in beside what they came to.
func (s *Service) Compare(ctx context.Context, p auth.Principal, a, b domain.BacktestID) (Comparison, error) {
	var both [2]Report

	for i, id := range []domain.BacktestID{a, b} {
		bt, err := s.deps.Repo.Backtest(ctx, id)
		if err != nil {
			return Comparison{}, err
		}

		if bt.OwnerID != p.User.ID {
			return Comparison{}, domain.ErrNotFound
		}

		if both[i], err = s.reportOf(ctx, bt); err != nil {
			return Comparison{}, err
		}
	}

	return Comparison{A: both[0], B: both[1], Differences: differences(both[0].Backtest, both[1].Backtest)}, nil
}
