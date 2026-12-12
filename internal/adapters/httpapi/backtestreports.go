package httpapi

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/backtests"
)

// backtestReportDTO is a backtest with what it came to: its report once it ended, and its
// equity curve so far.
type backtestReportDTO struct {
	Backtest backtestDTO `json:"backtest"`
	// Report is what it came to, worked out as it ended; absent before then, and for one
	// that never started.
	Report *backtestResultsDTO `json:"report,omitempty" validate:"optional"`
	// Equity is its equity curve so far, the oldest first: in each hour of its simulated
	// time (wider for a period over 100 days), the last valuation, and the highest and
	// lowest where they are others. It is valued after each run, fill and payout, and each
	// hour while it holds something or has orders resting.
	Equity []equityPointDTO `json:"equity"`
} // @name BacktestReport

type equityPointDTO struct {
	At     time.Time `json:"at" format:"date-time"`
	Cash   string    `json:"cash"`
	Equity string    `json:"equity"`
	// Normalized is equity over the starting cash: 1 where it started.
	Normalized string `json:"normalized"`
} // @name BacktestEquityPoint

// backtestResultsDTO is what a backtest came to.
type backtestResultsDTO struct {
	PnL      backtestPnLDTO      `json:"pnl"`
	Drawdown backtestDrawdownDTO `json:"drawdown"`
	// Trades are its trades, the first opened first, at most 10,000. A trade is a position
	// in one outcome of a market, from the buy that opened it to the sale or payout that
	// closed it. The comparison leaves them out.
	Trades     []backtestTradeDTO    `json:"trades"`
	TradeStats backtestTradeStatsDTO `json:"tradeStats"`
	// Markets are its profit and loss by market, the largest gain or loss first.
	Markets  []backtestMarketDTO `json:"markets"`
	Exposure backtestExposureDTO `json:"exposure"`
	// Approximations are where it could not be wholly true to the past: the prices' grain
	// and lag, and every flag with how many times it happened.
	Approximations backtestApproximationsDTO `json:"approximations"`
	Runs           backtestRunCountsDTO      `json:"runs"`
	// Sent is what its runs would have sent, counted by node and kind, the most first.
	Sent []backtestSentCountDTO `json:"sent"`
	// OrdersKept is how many of its orders its orders download has, at most 20,000.
	OrdersKept int `json:"ordersKept"`
} // @name BacktestResults

type backtestPnLDTO struct {
	// Total is its end equity less its starting cash.
	Total string `json:"total"`
	// Realized is what its sales and payouts made over what the shares cost.
	Realized string `json:"realized"`
	// Unrealized is what the shares still held at the end were worth then, at their last
	// price known, over what they cost.
	Unrealized string `json:"unrealized"`
	// Fees are every fee it paid, counted in the costs and proceeds above.
	Fees string `json:"fees"`
	// ReturnPercent is Total over the starting cash, in percent.
	ReturnPercent string `json:"returnPercent"`
} // @name BacktestPnL

// backtestDrawdownDTO is a backtest's deepest fall of equity from a high.
type backtestDrawdownDTO struct {
	Dollars string `json:"dollars"`
	// Percent is the fall over the high, in percent.
	Percent string `json:"percent"`
	High    string `json:"high"`
	Low     string `json:"low"`
	// Start is when it was at the high, before the fall; absent with no fall.
	Start *time.Time `json:"start,omitempty" validate:"optional" format:"date-time"`
	// Bottom is when it was lowest.
	Bottom *time.Time `json:"bottom,omitempty" validate:"optional" format:"date-time"`
	// End is when it got back to the high; absent if it never did.
	End *time.Time `json:"end,omitempty" validate:"optional" format:"date-time"`
} // @name BacktestDrawdown

type backtestTradeDTO struct {
	MarketID string `json:"marketId"`
	TokenID  string `json:"tokenId"`
	// Question and Outcome are as Polymarket has them now; empty where not known.
	Question string     `json:"question"`
	Outcome  string     `json:"outcome"`
	Opened   time.Time  `json:"opened" format:"date-time"`
	Closed   *time.Time `json:"closed,omitempty" validate:"optional" format:"date-time"`
	// ClosedBy is sale or payout; absent while it is open.
	ClosedBy string `json:"closedBy,omitempty" validate:"optional" enums:"sale,payout"`
	Open     bool   `json:"open"`
	Bought   string `json:"bought"` // shares
	Sold     string `json:"sold"`   // shares, those paid out included
	// Cost is what the shares bought cost, fees included.
	Cost string `json:"cost"`
	// Proceeds are what sales and payouts brought, fees taken off.
	Proceeds string `json:"proceeds"`
	Fees     string `json:"fees"`
	// Held and Value are the shares still held at the end and their worth then.
	Held  string `json:"held"`
	Value string `json:"value"`
	// PnL is Proceeds less Cost; for one still open, Proceeds and Value less Cost.
	PnL string `json:"pnl"`
} // @name BacktestTrade

type backtestTradeStatsDTO struct {
	Closed int `json:"closed"`
	// Open are the trades still open at the end, counted apart from the rest.
	Open   int `json:"open"`
	Wins   int `json:"wins"`
	Losses int `json:"losses"`
	// WinRatePercent is wins over closed trades, in percent; one even is neither.
	WinRatePercent string `json:"winRatePercent"`
	AvgWin         string `json:"avgWin"`
	// AvgLoss is a loss's average, below zero.
	AvgLoss string `json:"avgLoss"`
	// OpenPnL is the open trades' profit and loss at the end.
	OpenPnL string `json:"openPnl"`
} // @name BacktestTradeStats

type backtestMarketDTO struct {
	MarketID   string `json:"marketId"`
	Question   string `json:"question"`
	Trades     int    `json:"trades"`
	Open       int    `json:"open"`
	Bought     string `json:"bought"` // dollars spent on its shares, fees included
	Realized   string `json:"realized"`
	Unrealized string `json:"unrealized"`
	Fees       string `json:"fees"`
	PnL        string `json:"pnl"`
} // @name BacktestMarket

// backtestExposureDTO is the most a backtest had in open positions at once, at cost.
type backtestExposureDTO struct {
	Dollars string `json:"dollars"`
	// Percent is of the starting cash.
	Percent string     `json:"percent"`
	At      *time.Time `json:"at,omitempty" validate:"optional" format:"date-time"`
} // @name BacktestExposure

type backtestApproximationsDTO struct {
	// GrainSeconds is the step of the prices it went by; LagSeconds how late a price may
	// be, as one counts only once its bucket ended.
	GrainSeconds int               `json:"grainSeconds"`
	LagSeconds   int               `json:"lagSeconds"`
	Flags        []backtestFlagDTO `json:"flags"`
} // @name BacktestApproximations

type backtestRunCountsDTO struct {
	Total     int `json:"total"`
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
	// Cancelled are runs stopped: a Wait past the period's end, say.
	Cancelled int `json:"cancelled"`
	// Skipped are the runs in which a node set to skip in backtests was skipped;
	// SkippedNodes how many times such a node was.
	Skipped      int `json:"skipped"`
	SkippedNodes int `json:"skippedNodes"`
} // @name BacktestRunCounts

type backtestSentCountDTO struct {
	NodeID string `json:"nodeId"`
	Kind   string `json:"kind" enums:"telegram,question,webhook,http,dataset,agentTask"`
	Count  int    `json:"count"`
} // @name BacktestSentCount

func money(d decimal.Decimal) string { return d.StringFixed(2) }

func toBacktestReportDTO(r backtests.Report, trades bool) backtestReportDTO {
	out := backtestReportDTO{Backtest: toBacktestDTO(r.Backtest), Equity: make([]equityPointDTO, len(r.Equity))}

	for i, p := range r.Equity {
		norm := decimal.Zero
		if r.Backtest.Cash.IsPositive() {
			norm = p.Equity.DivRound(r.Backtest.Cash, 6)
		}

		out.Equity[i] = equityPointDTO{At: p.At, Cash: money(p.Cash), Equity: money(p.Equity), Normalized: norm.String()}
	}

	rep := r.Report
	if rep == nil {
		return out
	}

	res := &backtestResultsDTO{
		PnL: backtestPnLDTO{
			Total: money(rep.PnL.Total), Realized: money(rep.PnL.Realized), Unrealized: money(rep.PnL.Unrealized),
			Fees: money(rep.PnL.Fees), ReturnPercent: rep.PnL.Return.StringFixed(2),
		},
		Drawdown: backtestDrawdownDTO{
			Dollars: money(rep.Drawdown.Dollars), Percent: rep.Drawdown.Percent.StringFixed(2),
			High: money(rep.Drawdown.High), Low: money(rep.Drawdown.Low), Start: optionalTime(rep.Drawdown.Start),
			Bottom: optionalTime(rep.Drawdown.Bottom), End: optionalTime(rep.Drawdown.End),
		},
		Trades: []backtestTradeDTO{},
		TradeStats: backtestTradeStatsDTO{
			Closed: rep.TradeStats.Closed, Open: rep.TradeStats.Open, Wins: rep.TradeStats.Wins,
			Losses: rep.TradeStats.Losses, WinRatePercent: rep.TradeStats.WinRate.StringFixed(2),
			AvgWin: money(rep.TradeStats.AvgWin), AvgLoss: money(rep.TradeStats.AvgLoss),
			OpenPnL: money(rep.TradeStats.OpenPnL),
		},
		Markets: make([]backtestMarketDTO, len(rep.Markets)),
		Exposure: backtestExposureDTO{
			Dollars: money(rep.Exposure.Dollars), Percent: rep.Exposure.Percent.StringFixed(2), At: optionalTime(rep.Exposure.At),
		},
		Approximations: backtestApproximationsDTO{Flags: []backtestFlagDTO{}},
		Runs: backtestRunCountsDTO{
			Total: rep.Runs.Total, Succeeded: rep.Runs.Succeeded, Failed: rep.Runs.Failed, Cancelled: rep.Runs.Cancelled,
			Skipped: rep.Runs.Skipped, SkippedNodes: rep.Runs.SkippedNodes,
		},
		Sent:       make([]backtestSentCountDTO, len(rep.Sent)),
		OrdersKept: rep.OrdersKept,
	}

	if trades {
		res.Trades = make([]backtestTradeDTO, len(rep.Trades))
		for i, t := range rep.Trades {
			res.Trades[i] = backtestTradeDTO{
				MarketID: string(t.MarketID), TokenID: string(t.TokenID), Question: t.Question, Outcome: t.Outcome,
				Opened: t.Opened, Closed: optionalTime(t.Closed), ClosedBy: t.ClosedBy, Open: t.Open(),
				Bought: t.Bought.String(), Sold: t.Sold.String(), Cost: money(t.Cost), Proceeds: money(t.Proceeds),
				Fees: money(t.Fees), Held: t.Held.String(), Value: money(t.Value), PnL: money(t.PnL),
			}
		}
	}

	for i, m := range rep.Markets {
		res.Markets[i] = backtestMarketDTO{
			MarketID: string(m.MarketID), Question: m.Question, Trades: m.Trades, Open: m.Open, Bought: money(m.Bought),
			Realized: money(m.Realized), Unrealized: money(m.Unrealized), Fees: money(m.Fees), PnL: money(m.PnL),
		}
	}

	if s := out.Backtest.Summary; s != nil {
		res.Approximations = backtestApproximationsDTO{GrainSeconds: s.GrainSeconds, LagSeconds: s.GrainSeconds, Flags: s.Flags}
	}

	for i, sent := range rep.Sent {
		res.Sent[i] = backtestSentCountDTO{NodeID: string(sent.NodeID), Kind: sent.Kind, Count: sent.Count}
	}

	out.Report = res

	return out
}

// getBacktestReport is a backtest's report.
//
//	@Summary		A backtest's report
//	@Description	What a backtest came to: its profit and loss, its deepest drawdown, its trades and win rate,
//	@Description	its profit and loss by market, the most it held at once, where it was not true to the past, its
//	@Description	runs by outcome, and what it would have sent by node. The report is worked out as the backtest
//	@Description	ends; until then only the backtest and its equity curve so far are here.
//	@ID				getBacktestReport
//	@Tags			backtests
//	@Param			id	path		string	true	"Workflow ID"
//	@Param			bid	path		string	true	"Backtest ID"
//	@Success		200	{object}	backtestReportDTO
//	@Failure		401	{object}	errorBody	"unauthenticated"
//	@Failure		404	{object}	errorBody	"not_found"
//	@Security		SessionCookie
//	@Security		APIToken
//	@Router			/workflows/{id}/backtests/{bid}/report [get]
func (s *Server) getBacktestReport(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	r, err := s.backtests.Report(ctx, p, domain.WorkflowID(c.Param("id")), domain.BacktestID(c.Param("bid")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toBacktestReportDTO(r, true))
}

// listAllBacktests lists the user's backtests, of every workflow, newest first.
//
//	@Summary	List your backtests
//	@ID			listAllBacktests
//	@Tags		backtests
//	@Param		limit	query		int		false	"Page size"	minimum(1)
//	@Param		cursor	query		string	false	"nextCursor of the previous page"
//	@Success	200		{object}	backtestList
//	@Failure	400		{object}	errorBody	"invalid_input"
//	@Failure	401		{object}	errorBody	"unauthenticated"
//	@Failure	404		{object}	errorBody	"not_found: there are no backtests here"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/backtests [get]
func (s *Server) listAllBacktests(ctx context.Context, c *app.RequestContext) {
	f, err := pageFilter(c)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	p, _ := principal(c)

	page, err := s.backtests.Mine(ctx, p, f)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	out := backtestList{Backtests: make([]backtestDTO, len(page.Items)), NextCursor: page.NextCursor}
	for i, b := range page.Items {
		out.Backtests[i] = toBacktestDTO(b)
	}

	c.JSON(http.StatusOK, out)
}

// backtestSentDTO is something a backtest's run would have sent.
type backtestSentDTO struct {
	// RunID is the run it is on, an execution of the workflow's.
	RunID string  `json:"runId"`
	Sent  sentDTO `json:"sent"`
} // @name BacktestSentItem

type backtestSentPage struct {
	Items      []backtestSentDTO `json:"items"`
	NextCursor string            `json:"nextCursor,omitempty" validate:"optional"`
} // @name BacktestSentPage

// listBacktestSent lists what a backtest's runs would have sent, oldest first.
//
//	@Summary		What a backtest would have sent
//	@Description	The messages, webhooks, requests, dataset rows and tasks its runs kept instead of sending, the
//	@Description	oldest first, each with the run it is on. Personal settings' values are hidden from tokens and
//	@Description	agents not let see them.
//	@ID				listBacktestSent
//	@Tags			backtests
//	@Param			id		path		string	true	"Workflow ID"
//	@Param			bid		path		string	true	"Backtest ID"
//	@Param			node	query		string	false	"Only what this node would have sent"
//	@Param			kind	query		string	false	"Only of this kind"	Enums(telegram,question,webhook,http,dataset,agentTask)
//	@Param			limit	query		int		false	"Page size"	minimum(1)
//	@Param			cursor	query		string	false	"nextCursor of the previous page"
//	@Success		200		{object}	backtestSentPage
//	@Failure		400		{object}	errorBody	"invalid_input"
//	@Failure		401		{object}	errorBody	"unauthenticated"
//	@Failure		404		{object}	errorBody	"not_found"
//	@Security		SessionCookie
//	@Security		APIToken
//	@Router			/workflows/{id}/backtests/{bid}/sent [get]
func (s *Server) listBacktestSent(ctx context.Context, c *app.RequestContext) {
	f, err := pageFilter(c)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	p, _ := principal(c)

	page, err := s.backtests.Sent(ctx, p, domain.WorkflowID(c.Param("id")), domain.BacktestID(c.Param("bid")), ports.SentFilter{
		PageFilter: f, NodeID: domain.NodeID(c.Query("node")), Kind: c.Query("kind"),
	})
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	out := backtestSentPage{Items: make([]backtestSentDTO, len(page.Items)), NextCursor: page.NextCursor}
	for i, it := range page.Items {
		out.Items[i] = backtestSentDTO{RunID: string(it.Run), Sent: sentDTO{
			NodeID: string(it.Sent.NodeID), Kind: it.Sent.Kind, To: it.Sent.To, Method: it.Sent.Method,
			Headers: it.Sent.Headers, Payload: anyJSON(it.Sent.Payload), At: it.Sent.At,
		}}
	}

	c.JSON(http.StatusOK, out)
}

// exportBacktest downloads one of a backtest's tables as CSV.
//
//	@Summary		Download a backtest's trades, equity curve or orders
//	@Description	A CSV, a header row first. trades: a row a trade, the first opened first. equity: a row a
//	@Description	point of its equity curve, with its equity over the starting cash. orders: a row an order,
//	@Description	payouts as orders of type SETTLE, at most 20,000. Trades and orders are known once it ended;
//	@Description	its equity curve so far, at any time.
//	@ID				exportBacktest
//	@Tags			backtests
//	@Produce		text/csv
//	@Param			id		path		string	true	"Workflow ID"
//	@Param			bid		path		string	true	"Backtest ID"
//	@Param			table	path		string	true	"Which table"	Enums(trades,equity,orders)
//	@Success		200		{string}	string	"CSV, a header row first"
//	@Failure		400		{object}	errorBody	"invalid_input"
//	@Failure		401		{object}	errorBody	"unauthenticated"
//	@Failure		404		{object}	errorBody	"not_found"
//	@Failure		409		{object}	errorBody	"conflict: it has not ended"
//	@Security		SessionCookie
//	@Security		APIToken
//	@Router			/workflows/{id}/backtests/{bid}/csv/{table} [get]
func (s *Server) exportBacktest(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)
	bid := c.Param("bid")

	t, err := s.backtests.Export(ctx, p, domain.WorkflowID(c.Param("id")), domain.BacktestID(bid), c.Param("table"))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	var buf bytes.Buffer

	w := csv.NewWriter(&buf)
	_ = w.Write(t.Columns)

	for _, row := range t.Rows {
		line := make([]string, len(row))
		for i, v := range row {
			// Every text a spreadsheet could take for a formula kept text: a market's
			// question, say, is anyone's.
			line[i] = backtests.Cell(v)
			if _, text := v.(string); text {
				line[i] = cell(line[i])
			}
		}

		_ = w.Write(line)
	}

	w.Flush()

	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="backtest-%s-%s.csv"`, shortID(bid), t.Name))
	c.Data(http.StatusOK, "text/csv; charset=utf-8", buf.Bytes())
}

// shortID is the end of an ID, for a file's name: a backtest's ID starts with its time,
// and ends at random.
func shortID(id string) string {
	id = strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r == '-' {
			return r
		}

		return -1
	}, strings.ToLower(id))

	return id[max(len(id)-8, 0):]
}

// backtestDatasetRequest asks for a backtest's trades or equity curve as a new dataset.
type backtestDatasetRequest struct {
	// Table is what to save: trades, a row a trade; or equity, a row a point of its curve.
	Table string `json:"table" enums:"trades,equity"`
	// Name is the new dataset's: lower-case letters, digits, - and _, up to 64.
	Name string `json:"name"`
} // @name BacktestDatasetRequest

// saveBacktestDataset saves a backtest's trades or equity curve as a new dataset.
//
//	@Summary		Save a backtest's trades or equity curve as a dataset
//	@Description	A new dataset of yours, a row a trade or a point, its columns those of the CSV, numbers as
//	@Description	numbers: for notebooks to read. Within the limits datasets have, and only where an admin lets
//	@Description	you use datasets. The backtest must have ended.
//	@ID				saveBacktestDataset
//	@Tags			backtests
//	@Param			id		path		string					true	"Workflow ID"
//	@Param			bid		path		string					true	"Backtest ID"
//	@Param			body	body		backtestDatasetRequest	true	"What to save, and the dataset's name"
//	@Success		201		{object}	datasetDTO
//	@Failure		400		{object}	errorBody	"invalid_input"
//	@Failure		401		{object}	errorBody	"unauthenticated"
//	@Failure		403		{object}	errorBody	"forbidden, or data_off: datasets are not open to you"
//	@Failure		404		{object}	errorBody	"not_found"
//	@Failure		409		{object}	errorBody	"conflict: it has not ended; dataset_exists; dataset_full"
//	@Security		SessionCookie
//	@Security		APIToken
//	@Router			/workflows/{id}/backtests/{bid}/dataset [post]
func (s *Server) saveBacktestDataset(ctx context.Context, c *app.RequestContext) {
	var req backtestDatasetRequest
	if err := decodeJSON(c, &req); err != nil {
		s.fail(ctx, c, err)
		return
	}

	p, _ := principal(c)

	d, err := s.backtests.SaveAsDataset(ctx, p, domain.WorkflowID(c.Param("id")), domain.BacktestID(c.Param("bid")), req.Table, req.Name)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusCreated, toDatasetDTO(d))
}

type backtestDifferenceDTO struct {
	// Kind is what they differ in: workflow, two workflows; version, two versions of one;
	// period; length, of the period; cash, the starting cash; grain, of the prices.
	Kind string `json:"kind" enums:"workflow,version,period,length,cash,grain"`
	Text string `json:"text"`
} // @name BacktestDifference

// backtestComparisonDTO is two backtests side by side.
type backtestComparisonDTO struct {
	// A and B are each backtest's report, without its trades, and its equity curve, each
	// point's normalized value its equity over its own starting cash.
	A backtestReportDTO `json:"a"`
	B backtestReportDTO `json:"b"`
	// Differences say what they differ in beside what they came to: their workflows or
	// versions, periods, starting cash and prices' grain.
	Differences []backtestDifferenceDTO `json:"differences"`
} // @name BacktestComparison

// compareBacktests is two of the user's backtests side by side.
//
//	@Summary		Compare two backtests
//	@Description	Two of your backtests side by side, of one workflow or two: each one's key numbers, flags and
//	@Description	equity curve, normalized to its own starting cash, and what they differ in.
//	@ID				compareBacktests
//	@Tags			backtests
//	@Param			a	query		string	true	"A backtest's ID"
//	@Param			b	query		string	true	"The other's ID"
//	@Success		200	{object}	backtestComparisonDTO
//	@Failure		400	{object}	errorBody	"invalid_input"
//	@Failure		401	{object}	errorBody	"unauthenticated"
//	@Failure		404	{object}	errorBody	"not_found"
//	@Security		SessionCookie
//	@Security		APIToken
//	@Router			/backtests/compare [get]
func (s *Server) compareBacktests(ctx context.Context, c *app.RequestContext) {
	a, b := c.Query("a"), c.Query("b")
	if a == "" || b == "" {
		s.fail(ctx, c, fmt.Errorf("%w: give two backtests, as a and b", domain.ErrInvalidInput))
		return
	}

	p, _ := principal(c)

	cmp, err := s.backtests.Compare(ctx, p, domain.BacktestID(a), domain.BacktestID(b))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	out := backtestComparisonDTO{
		A: toBacktestReportDTO(cmp.A, false), B: toBacktestReportDTO(cmp.B, false),
		Differences: make([]backtestDifferenceDTO, len(cmp.Differences)),
	}

	for i, d := range cmp.Differences {
		out.Differences[i] = backtestDifferenceDTO{Kind: d.Kind, Text: d.Text}
	}

	c.JSON(http.StatusOK, out)
}
