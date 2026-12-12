package backtests

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// What of a backtest's report can be taken out: its trades, its equity curve and its
// orders, each a table, for a CSV or a dataset.

// What a backtest's tables are.
const (
	TableTrades = "trades"
	TableEquity = "equity"
	TableOrders = "orders"
)

// Table is a table of a backtest's: its columns, and its rows, a value a column. A value
// is text, a decimal, a time (zero for none), a whole number or a yes or no.
type Table struct {
	Name    string
	Columns []string
	Rows    [][]any
}

// tradeTable is a backtest's trades, a row each, the first opened first.
func tradeTable(trades []domain.BacktestTrade) Table {
	t := Table{Name: TableTrades, Columns: []string{
		"opened", "closed", "closed_by", "open", "market", "question", "outcome", "token_id", "bought", "sold", "cost",
		"proceeds", "fees", "held", "value", "pnl",
	}}

	for _, tr := range trades {
		t.Rows = append(t.Rows, []any{
			tr.Opened, tr.Closed, tr.ClosedBy, tr.Open(), string(tr.MarketID), tr.Question, tr.Outcome,
			string(tr.TokenID), tr.Bought, tr.Sold, tr.Cost, tr.Proceeds, tr.Fees, tr.Held, tr.Value, tr.PnL,
		})
	}

	return t
}

// equityTable is a backtest's equity curve, a row a point, with each point's equity over
// the start cash.
func equityTable(points []domain.EquityPoint, cash decimal.Decimal) Table {
	t := Table{Name: TableEquity, Columns: []string{"at", "cash", "equity", "normalized"}}

	for _, p := range points {
		t.Rows = append(t.Rows, []any{p.At, p.Cash, p.Equity, normalized(p.Equity, cash)})
	}

	return t
}

// normalized is equity over the start cash: 1 for where it started.
func normalized(equity, cash decimal.Decimal) decimal.Decimal {
	if !cash.IsPositive() {
		return decimal.Zero
	}

	return equity.DivRound(cash, 6)
}

// orderTable is a backtest's orders, a row each, the oldest first: its payouts too, as
// orders of type SETTLE. What a market and an outcome are called comes from its trades.
func orderTable(orders []domain.PlacedOrder, trades []domain.BacktestTrade) Table {
	called := map[domain.TokenID]domain.BacktestTrade{}
	for _, tr := range trades {
		called[tr.TokenID] = tr
	}

	t := Table{Name: TableOrders, Columns: []string{
		"at", "node", "run_id", "market", "question", "outcome", "token_id", "side", "type", "price", "shares",
		"dollars", "status", "filled_shares", "filled_dollars", "fees", "reason", "trader", "trader_label", "order_id",
	}}

	for _, o := range orders {
		shares, dollars, fees := o.Totals()
		name := called[o.TokenID]

		t.Rows = append(t.Rows, []any{
			o.CreatedAt, string(o.NodeID), string(o.ExecutionID), string(o.MarketID), name.Question, name.Outcome,
			string(o.TokenID), string(o.Side), string(o.Type), o.Price, o.Shares, o.Dollars, string(o.Status), shares,
			dollars, fees, o.Reason, string(o.Trader), o.TraderLabel, string(o.ID),
		})
	}

	return t
}

// Cell is a table's value as text: a decimal as written, a time in RFC 3339, none empty.
func Cell(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case decimal.Decimal:
		return x.String()
	case time.Time:
		if x.IsZero() {
			return ""
		}

		return x.UTC().Format(time.RFC3339)
	case bool:
		if x {
			return "true"
		}

		return "false"
	default:
		return fmt.Sprint(x)
	}
}

// rowsOf are a table's rows as a dataset's, a JSON object each: a decimal a number, a time
// in RFC 3339, none null.
func rowsOf(t Table) ([]json.RawMessage, error) {
	out := make([]json.RawMessage, 0, len(t.Rows))

	for _, row := range t.Rows {
		obj := make(map[string]any, len(t.Columns))

		for i, col := range t.Columns {
			switch x := row[i].(type) {
			case decimal.Decimal:
				obj[col] = json.Number(x.String())
			case time.Time:
				if x.IsZero() {
					obj[col] = nil
				} else {
					obj[col] = x.UTC().Format(time.RFC3339)
				}
			default:
				obj[col] = x
			}
		}

		raw, err := json.Marshal(obj)
		if err != nil {
			return nil, err
		}

		out = append(out, raw)
	}

	return out, nil
}

// Comparison is two backtests side by side: each with its report and equity, and how
// they differ in what they replayed.
type Comparison struct {
	A, B        Report
	Differences []Difference
}

// What two backtests compared may differ in.
const (
	DiffWorkflow = "workflow" // two workflows
	DiffVersion  = "version"  // two versions of one workflow
	DiffPeriod   = "period"   // two periods
	DiffLength   = "length"   // periods of two lengths
	DiffCash     = "cash"     // two starting cashes
	DiffGrain    = "grain"    // prices of two grains
)

// Difference is something two backtests compared differ in, said plainly.
type Difference struct {
	Kind string
	Text string
}

// differences say what two backtests differ in, beside what they came to: what they
// replayed, over what, with what.
func differences(a, b domain.Backtest) []Difference {
	var out []Difference

	add := func(kind, format string, args ...any) {
		out = append(out, Difference{Kind: kind, Text: fmt.Sprintf(format, args...)})
	}

	if a.WorkflowID != b.WorkflowID {
		add(DiffWorkflow, "They replay two workflows: %q and %q.", a.Workflow.Name, b.Workflow.Name)
	} else if a.Workflow.Version != b.Workflow.Version {
		add(DiffVersion, "They replay two versions of the workflow: %d and %d.", a.Workflow.Version, b.Workflow.Version)
	}

	if !a.From.Equal(b.From) || !a.To.Equal(b.To) {
		add(DiffPeriod, "Their periods differ: %s to %s, and %s to %s. The chart draws each curve from its own start.",
			stamp(a.From), stamp(a.To), stamp(b.From), stamp(b.To))
	}

	if la, lb := a.To.Sub(a.From), b.To.Sub(b.From); la != lb {
		add(DiffLength, "Their periods are of different lengths: %s and %s.", length(la), length(lb))
	}

	if !a.Cash.Equal(b.Cash) {
		add(DiffCash, "They started with different cash: $%s and $%s. Compare their returns in percent, not dollars.",
			a.Cash.StringFixed(2), b.Cash.StringFixed(2))
	}

	if a.Summary != nil && b.Summary != nil && a.Summary.Grain != b.Summary.Grain {
		add(DiffGrain, "They went by prices of different grains: %s and %s apart.", length(a.Summary.Grain), length(b.Summary.Grain))
	}

	return out
}

func stamp(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04 UTC")
}

// length says a duration in days, hours or minutes.
func length(d time.Duration) string {
	switch {
	case d >= day && d%day == 0:
		return plural(int(d/day), "day")
	case d >= time.Hour && d%time.Hour == 0:
		return plural(int(d/time.Hour), "hour")
	case d >= time.Minute && d%time.Minute == 0:
		return plural(int(d/time.Minute), "minute")
	}

	return d.String()
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}

	return fmt.Sprintf("%d %ss", n, unit)
}
