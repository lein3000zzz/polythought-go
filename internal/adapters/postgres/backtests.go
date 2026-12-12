package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

var _ ports.BacktestRepository = (*Backtests)(nil)

// Backtests keeps backtests and their equity as they went. Their runs are executions,
// marked with backtest_id.
type Backtests struct {
	db *DB
}

func NewBacktests(db *DB) *Backtests {
	return &Backtests{db: db}
}

// backtestWorkflowDoc is the workflow a backtest replays, as saved when it was asked for.
type backtestWorkflowDoc struct {
	Name       string          `json:"name"`
	Definition json.RawMessage `json:"definition"`
}

// summaryDoc is how a backtest's summary is stored.
type summaryDoc struct {
	StartCash decimal.Decimal `json:"startCash"`
	Cash      decimal.Decimal `json:"cash"`
	EndEquity decimal.Decimal `json:"endEquity"`
	PnL       decimal.Decimal `json:"pnl"`
	Runs      int             `json:"runs"`
	Orders    int             `json:"orders"`
	Fills     int             `json:"fills"`
	Payouts   int             `json:"payouts"`
	GrainSecs int64           `json:"grainSeconds"`
	Stopped   string          `json:"stopped,omitempty"`
	Flags     []flagDoc       `json:"flags,omitempty"`
}

type flagDoc struct {
	Kind   string `json:"kind"`
	NodeID string `json:"nodeId,omitempty"`
	Text   string `json:"text"`
	Count  int    `json:"count"`
}

func summaryOf(s *domain.BacktestSummary) (*string, error) {
	if s == nil {
		return nil, nil
	}

	doc := summaryDoc{
		StartCash: s.StartCash, Cash: s.Cash, EndEquity: s.EndEquity, PnL: s.PnL, Runs: s.Runs, Orders: s.Orders,
		Fills: s.Fills, Payouts: s.Payouts, GrainSecs: int64(s.Grain / time.Second), Stopped: s.Stopped,
	}

	for _, f := range s.Flags {
		doc.Flags = append(doc.Flags, flagDoc{Kind: f.Kind, NodeID: string(f.NodeID), Text: f.Text, Count: f.Count})
	}

	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}

	text := string(raw)

	return &text, nil
}

func fromSummaryDoc(raw *string) (*domain.BacktestSummary, error) {
	if raw == nil {
		return nil, nil
	}

	dec := json.NewDecoder(strings.NewReader(*raw))
	dec.UseNumber()

	var doc summaryDoc
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("postgres: decode a backtest's summary: %w", err)
	}

	s := &domain.BacktestSummary{
		StartCash: doc.StartCash, Cash: doc.Cash, EndEquity: doc.EndEquity, PnL: doc.PnL, Runs: doc.Runs,
		Orders: doc.Orders, Fills: doc.Fills, Payouts: doc.Payouts, Grain: time.Duration(doc.GrainSecs) * time.Second,
		Stopped: doc.Stopped,
	}

	for _, f := range doc.Flags {
		s.Flags = append(s.Flags, domain.BacktestFlag{Kind: f.Kind, NodeID: domain.NodeID(f.NodeID), Text: f.Text, Count: f.Count})
	}

	return s, nil
}

func (r *Backtests) CreateBacktest(ctx context.Context, b domain.Backtest) error {
	def, err := encodeWorkflowDefinition(b.Workflow.Nodes, b.Workflow.Connections, b.Workflow.Borrowed)
	if err != nil {
		return err
	}

	wf, err := json.Marshal(backtestWorkflowDoc{Name: b.Workflow.Name, Definition: json.RawMessage(def)})
	if err != nil {
		return err
	}

	summary, err := summaryOf(b.Summary)
	if err != nil {
		return err
	}

	_, err = r.db.conn(ctx).ExecContext(ctx, `
		INSERT INTO backtests (id, workflow_id, owner_id, workflow_version, workflow, period_from, period_to, cash,
		                       status, error, created_at, summary)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		string(b.ID), string(b.WorkflowID), string(b.OwnerID), b.Workflow.Version, string(wf), b.From.UTC(), b.To.UTC(),
		b.Cash, string(b.Status), b.Error, b.CreatedAt.UTC(), summary)

	return err
}

const backtestColumns = `
	SELECT id, workflow_id, owner_id, workflow_version, workflow, period_from, period_to, cash, status, error,
	       created_at, started_at, finished_at, progress_at, runs, summary
	FROM backtests`

func scanBacktest(row interface{ Scan(...any) error }) (domain.Backtest, error) {
	var (
		b                             domain.Backtest
		id, workflow, owner           uuid.UUID
		version, runs                 int
		wf                            string
		started, finished, progressAt *time.Time
		summary                       *string
		status                        string
	)

	err := row.Scan(&id, &workflow, &owner, &version, &wf, &b.From, &b.To, &b.Cash, &status, &b.Error, &b.CreatedAt,
		&started, &finished, &progressAt, &runs, &summary)
	if err != nil {
		return domain.Backtest{}, err
	}

	var doc backtestWorkflowDoc
	if err := json.Unmarshal([]byte(wf), &doc); err != nil {
		return domain.Backtest{}, fmt.Errorf("postgres: decode a backtest's workflow: %w", err)
	}

	nodes, conns, borrowed, err := decodeWorkflowDefinition(string(doc.Definition))
	if err != nil {
		return domain.Backtest{}, err
	}

	b.ID, b.WorkflowID, b.OwnerID = domain.BacktestID(id.String()), domain.WorkflowID(workflow.String()), domain.UserID(owner.String())
	b.Workflow = domain.Workflow{
		ID: b.WorkflowID, OwnerID: b.OwnerID, Name: doc.Name, Nodes: nodes, Connections: conns, Version: version,
		Borrowed: borrowed,
	}
	b.Status = domain.BacktestStatus(status)
	b.From, b.To, b.CreatedAt = b.From.UTC(), b.To.UTC(), b.CreatedAt.UTC()
	b.StartedAt, b.FinishedAt = timeOf(started), timeOf(finished)
	b.Progress = domain.BacktestProgress{At: timeOf(progressAt), Runs: runs}

	if b.Summary, err = fromSummaryDoc(summary); err != nil {
		return domain.Backtest{}, err
	}

	return b, nil
}

func (r *Backtests) Backtest(ctx context.Context, id domain.BacktestID) (domain.Backtest, error) {
	bid, err := parseID(id)
	if err != nil {
		return domain.Backtest{}, err
	}

	rows, err := r.db.conn(ctx).QueryContext(ctx, backtestColumns+` WHERE id = $1`, bid)
	if err != nil {
		return domain.Backtest{}, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return domain.Backtest{}, err
		}

		return domain.Backtest{}, domain.ErrNotFound
	}

	return scanBacktest(rows)
}

func (r *Backtests) Backtests(ctx context.Context, workflow domain.WorkflowID, f ports.PageFilter) (ports.Page[domain.Backtest], error) {
	wid, err := parseID(workflow)
	if err != nil {
		return ports.Page[domain.Backtest]{}, err
	}

	limit := pageLimit(f.Limit)
	args := []any{wid, limit}
	where := `workflow_id = $1`

	if f.Cursor != "" {
		before, err := uuid.Parse(f.Cursor)
		if err != nil {
			return ports.Page[domain.Backtest]{}, domain.ErrInvalidInput
		}

		where += ` AND id < $3`
		args = append(args, before)
	}

	rows, err := r.db.conn(ctx).QueryContext(ctx, backtestColumns+` WHERE `+where+` ORDER BY id DESC LIMIT $2`, args...)
	if err != nil {
		return ports.Page[domain.Backtest]{}, err
	}
	defer func() { _ = rows.Close() }()

	page := ports.Page[domain.Backtest]{Items: []domain.Backtest{}}

	for rows.Next() {
		b, err := scanBacktest(rows)
		if err != nil {
			return ports.Page[domain.Backtest]{}, err
		}

		page.Items = append(page.Items, b)
	}

	if err := rows.Err(); err != nil {
		return ports.Page[domain.Backtest]{}, err
	}

	if len(page.Items) == limit {
		page.NextCursor = string(page.Items[len(page.Items)-1].ID)
	}

	return page, nil
}

func (r *Backtests) BacktestsIn(ctx context.Context, statuses ...domain.BacktestStatus) ([]domain.Backtest, error) {
	names := make([]string, len(statuses))
	for i, s := range statuses {
		names[i] = string(s)
	}

	rows, err := r.db.conn(ctx).QueryContext(ctx, backtestColumns+` WHERE status = ANY($1::text[]) ORDER BY created_at, id`, names)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []domain.Backtest

	for rows.Next() {
		b, err := scanBacktest(rows)
		if err != nil {
			return nil, err
		}

		out = append(out, b)
	}

	return out, rows.Err()
}

func (r *Backtests) SaveBacktest(ctx context.Context, b domain.Backtest) error {
	summary, err := summaryOf(b.Summary)
	if err != nil {
		return err
	}

	res, err := r.db.conn(ctx).ExecContext(ctx, `
		UPDATE backtests SET status = $2, error = $3, started_at = $4, finished_at = $5, progress_at = $6, runs = $7,
		                     summary = $8
		WHERE id = $1`,
		string(b.ID), string(b.Status), b.Error, timePtr(b.StartedAt), timePtr(b.FinishedAt), timePtr(b.Progress.At),
		b.Progress.Runs, summary)

	return affectedOne(res, err)
}

func (r *Backtests) AddEquity(ctx context.Context, id domain.BacktestID, points []domain.EquityPoint) error {
	if len(points) == 0 {
		return nil
	}

	var (
		sb   strings.Builder
		args = []any{string(id)}
	)

	sb.WriteString(`INSERT INTO backtest_equity (backtest_id, at, cash, equity) VALUES `)

	for i, p := range points {
		if i > 0 {
			sb.WriteString(", ")
		}

		n := len(args)
		fmt.Fprintf(&sb, "($1, $%d, $%d, $%d)", n+1, n+2, n+3)
		args = append(args, p.At.UTC(), p.Cash, p.Equity)
	}

	sb.WriteString(` ON CONFLICT (backtest_id, at) DO UPDATE SET cash = EXCLUDED.cash, equity = EXCLUDED.equity`)

	_, err := r.db.conn(ctx).ExecContext(ctx, sb.String(), args...)

	return err
}

func (r *Backtests) Equity(ctx context.Context, id domain.BacktestID) ([]domain.EquityPoint, error) {
	bid, err := parseID(id)
	if err != nil {
		return nil, err
	}

	rows, err := r.db.conn(ctx).QueryContext(ctx, `SELECT at, cash, equity FROM backtest_equity WHERE backtest_id = $1 ORDER BY at`, bid)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []domain.EquityPoint

	for rows.Next() {
		var p domain.EquityPoint
		if err := rows.Scan(&p.At, &p.Cash, &p.Equity); err != nil {
			return nil, err
		}

		p.At = p.At.UTC()
		out = append(out, p)
	}

	return out, rows.Err()
}

func (r *Backtests) DeleteBacktestsBefore(ctx context.Context, before time.Time) (int64, error) {
	res, err := r.db.conn(ctx).ExecContext(ctx, `DELETE FROM backtests WHERE finished_at < $1`, before.UTC())
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}
