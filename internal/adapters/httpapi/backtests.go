package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/backtests"
)

// BacktestService replays workflows over past periods: backtests.
type BacktestService interface {
	Start(ctx context.Context, p auth.Principal, id domain.WorkflowID, a backtests.Ask) (domain.Backtest, error)
	Get(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID) (domain.Backtest, error)
	List(ctx context.Context, p auth.Principal, wf domain.WorkflowID, f ports.PageFilter) (ports.Page[domain.Backtest], error)
	Runs(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID, q backtests.RunQuery) (ports.Page[domain.Execution], error)
	Cancel(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID) (domain.Backtest, error)
	Mine(ctx context.Context, p auth.Principal, f ports.PageFilter) (ports.Page[domain.Backtest], error)
	Report(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID) (backtests.Report, error)
	Sent(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID, f ports.SentFilter) (ports.Page[domain.BacktestSent], error)
	Export(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID, table string) (backtests.Table, error)
	SaveAsDataset(ctx context.Context, p auth.Principal, wf domain.WorkflowID, id domain.BacktestID, table, name string) (domain.Dataset, error)
	Compare(ctx context.Context, p auth.Principal, a, b domain.BacktestID) (backtests.Comparison, error)
}

// backtestRequest asks for a backtest: the workflow as saved, replayed over a past period.
type backtestRequest struct {
	// From and To are the period to replay, from included and to not: to no later than
	// now, and no longer than the admin lets, 90 days unless they said otherwise.
	From time.Time `json:"from" format:"date-time"`
	To   time.Time `json:"to" format:"date-time"`
	// Cash is what the backtest's paper account starts with, in dollars; left out, what a
	// paper account starts with.
	Cash string `json:"cash,omitempty" validate:"optional"`
	// Version is the workflow's version to replay, which must be the one saved now; left
	// out, whichever that is.
	Version int `json:"version,omitempty" validate:"optional"`
} // @name BacktestRequest

// backtestDTO is a backtest: how it stands, and what it came to so far.
type backtestDTO struct {
	ID         string `json:"id"`
	WorkflowID string `json:"workflowId"`
	// WorkflowName is the workflow's name as saved when the backtest was asked for.
	WorkflowName string `json:"workflowName"`
	// WorkflowVersion is the version of the workflow it replays, as saved when it was asked
	// for.
	WorkflowVersion int       `json:"workflowVersion"`
	From            time.Time `json:"from" format:"date-time"`
	To              time.Time `json:"to" format:"date-time"`
	// Cash is what its paper account started with.
	Cash string `json:"cash"`
	// Status: queued, waiting its turn, one per user at a time; running; succeeded, done;
	// failed, error saying why; cancelled.
	Status string `json:"status" enums:"queued,running,succeeded,failed,cancelled"`
	// Error is why it failed or was cancelled.
	Error      string     `json:"error,omitempty" validate:"optional"`
	CreatedAt  time.Time  `json:"createdAt" format:"date-time"`
	StartedAt  *time.Time `json:"startedAt,omitempty" validate:"optional" format:"date-time"`
	FinishedAt *time.Time `json:"finishedAt,omitempty" validate:"optional" format:"date-time"`
	// Progress is how far it has come through its period.
	Progress backtestProgressDTO `json:"progress"`
	// Summary is what it came to, so far while it runs; absent before it starts.
	Summary *backtestSummaryDTO `json:"summary,omitempty" validate:"optional"`
} // @name Backtest

type backtestProgressDTO struct {
	// At is the simulated time it has reached; absent before it starts.
	At *time.Time `json:"at,omitempty" validate:"optional" format:"date-time"`
	// Percent is how much of its period it has replayed, 0 to 100.
	Percent int `json:"percent"`
	Runs    int `json:"runs"`
} // @name BacktestProgress

// backtestSummaryDTO is what a backtest came to.
type backtestSummaryDTO struct {
	StartCash string `json:"startCash"`
	// Cash is its paper cash at the end.
	Cash string `json:"cash"`
	// EndEquity is its cash and its open positions, each at its last price known at the end.
	EndEquity string `json:"endEquity"`
	// PnL is its end equity less its start cash.
	PnL    string `json:"pnl"`
	Runs   int    `json:"runs"`
	Orders int    `json:"orders"`
	Fills  int    `json:"fills"`
	// Payouts are its holdings paid out as their markets resolved, at 1 or 0 a share.
	Payouts int `json:"payouts"`
	// GrainSeconds is the step of the prices it went by: the finest Polymarket keeps for
	// its period, a minute for the last 7 days, 5 minutes for 60, 30 for 90, 3 hours beyond.
	// A price counts only once its bucket ended, so its prices lag by up to one bucket.
	GrainSeconds int `json:"grainSeconds"`
	// Stopped says why it ended before its period did, if it did.
	Stopped string `json:"stopped,omitempty" validate:"optional"`
	// Flags are where it could not be wholly true to the past.
	Flags []backtestFlagDTO `json:"flags"`
} // @name BacktestSummary

// backtestFlagDTO is something a backtest did otherwise than the past would have.
type backtestFlagDTO struct {
	// Kind: lookahead, something read as it is now; live, a node run live, seeing today;
	// skipped, a node skipped; assumedFill, a fill at the historical price plus the assumed
	// spread; recordedFill, a fill against a recorded best bid or ask; noTrades, no past
	// trades to fill against; queue, a resting order with no recorded depth; copySizing, a
	// trader's portfolio value as it is now; dropped, a schedule's time passed over;
	// assumedBook, a book made of the historical price; reconstructed, a trader's positions
	// rebuilt from their trades; weather, the weather as it was read with a limit, such as a
	// forecast from an earlier run; note, anything else.
	Kind string `json:"kind" enums:"lookahead,live,skipped,assumedFill,recordedFill,noTrades,queue,copySizing,dropped,assumedBook,reconstructed,weather,note"`
	// NodeID is the node it is about; absent for the whole backtest.
	NodeID string `json:"nodeId,omitempty" validate:"optional"`
	Text   string `json:"text"`
	// Count is how many times it happened.
	Count int `json:"count"`
} // @name BacktestFlag

type backtestList struct {
	Backtests  []backtestDTO `json:"backtests"`
	NextCursor string        `json:"nextCursor,omitempty" validate:"optional"`
} // @name BacktestList

func toBacktestDTO(b domain.Backtest) backtestDTO {
	out := backtestDTO{
		ID: string(b.ID), WorkflowID: string(b.WorkflowID), WorkflowName: b.Workflow.Name, WorkflowVersion: b.Workflow.Version,
		From: b.From, To: b.To,
		Cash: b.Cash.String(), Status: string(b.Status), Error: b.Error, CreatedAt: b.CreatedAt,
		StartedAt: optionalTime(b.StartedAt), FinishedAt: optionalTime(b.FinishedAt),
		Progress: backtestProgressDTO{At: optionalTime(b.Progress.At), Runs: b.Progress.Runs},
	}

	if span := b.To.Sub(b.From); span > 0 && !b.Progress.At.IsZero() {
		out.Progress.Percent = int(min(max(b.Progress.At.Sub(b.From)*100/span, 0), 100))
	}

	if b.Status == domain.BacktestSucceeded {
		out.Progress.Percent = 100
	}

	if s := b.Summary; s != nil {
		out.Summary = &backtestSummaryDTO{
			StartCash: s.StartCash.String(), Cash: s.Cash.StringFixed(2), EndEquity: s.EndEquity.StringFixed(2),
			PnL: s.PnL.StringFixed(2), Runs: s.Runs, Orders: s.Orders, Fills: s.Fills, Payouts: s.Payouts,
			GrainSeconds: int(s.Grain / time.Second), Stopped: s.Stopped, Flags: make([]backtestFlagDTO, len(s.Flags)),
		}

		for i, f := range s.Flags {
			out.Summary.Flags[i] = backtestFlagDTO{Kind: f.Kind, NodeID: string(f.NodeID), Text: f.Text, Count: f.Count}
		}
	}

	return out
}

// startBacktest queues a backtest of a workflow as saved.
//
//	@Summary		Backtest a workflow
//	@Description	Replays the workflow, as saved, over a past period on a simulated clock, in the background:
//	@Description	its schedules fire as they would have, its nodes read data as it was then, its orders fill on
//	@Description	paper against history, and nothing reaches the outside. It runs once its turn comes, one per
//	@Description	user at a time. Poll it for its progress and summary; its runs are executions of its own.
//	@ID				startBacktest
//	@Tags			backtests
//	@Param			id		path		string			true	"Workflow ID"
//	@Param			body	body		backtestRequest	true	"The period, and the starting cash"
//	@Success		202		{object}	backtestDTO		"Queued"
//	@Failure		400		{object}	errorBody		"invalid_input, invalid_workflow, or not_backtestable: a trigger or node it cannot replay, named"
//	@Failure		401		{object}	errorBody		"unauthenticated"
//	@Failure		403		{object}	errorBody		"forbidden, or backtests_off: an admin turned backtests off"
//	@Failure		404		{object}	errorBody		"not_found"
//	@Failure		409		{object}	errorBody		"conflict: the workflow is at another version now"
//	@Failure		429		{object}	errorBody		"rate_limited: too many of your backtests wait or run"
//	@Security		SessionCookie
//	@Security		APIToken
//	@Router			/workflows/{id}/backtests [post]
func (s *Server) startBacktest(ctx context.Context, c *app.RequestContext) {
	var req backtestRequest
	if err := decodeJSON(c, &req); err != nil {
		s.fail(ctx, c, err)
		return
	}

	ask := backtests.Ask{From: req.From, To: req.To, Version: req.Version}

	if cash := strings.TrimSpace(req.Cash); cash != "" {
		d, err := decimal.NewFromString(cash)
		if err != nil {
			s.fail(ctx, c, fmt.Errorf("%w: cash is a number of dollars, like 1000", domain.ErrInvalidInput))
			return
		}

		ask.Cash = d
	}

	p, _ := principal(c)

	b, err := s.backtests.Start(ctx, p, domain.WorkflowID(c.Param("id")), ask)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusAccepted, toBacktestDTO(b))
}

// listBacktests lists a workflow's backtests, newest first.
//
//	@Summary	List backtests
//	@ID			listBacktests
//	@Tags		backtests
//	@Param		id		path		string	true	"Workflow ID"
//	@Param		limit	query		int		false	"Page size"	minimum(1)
//	@Param		cursor	query		string	false	"nextCursor of the previous page"
//	@Success	200		{object}	backtestList
//	@Failure	400		{object}	errorBody	"invalid_input"
//	@Failure	401		{object}	errorBody	"unauthenticated"
//	@Failure	404		{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id}/backtests [get]
func (s *Server) listBacktests(ctx context.Context, c *app.RequestContext) {
	f, err := pageFilter(c)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	p, _ := principal(c)

	page, err := s.backtests.List(ctx, p, domain.WorkflowID(c.Param("id")), f)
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

// getBacktest is a backtest: its status, progress and summary.
//
//	@Summary	Get a backtest
//	@ID			getBacktest
//	@Tags		backtests
//	@Param		id	path		string	true	"Workflow ID"
//	@Param		bid	path		string	true	"Backtest ID"
//	@Success	200	{object}	backtestDTO
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	404	{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id}/backtests/{bid} [get]
func (s *Server) getBacktest(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	b, err := s.backtests.Get(ctx, p, domain.WorkflowID(c.Param("id")), domain.BacktestID(c.Param("bid")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toBacktestDTO(b))
}

// cancelBacktest cancels a backtest waiting or running.
//
//	@Summary		Cancel a backtest
//	@Description	One waiting never starts; one running stops where it is, keeping what it came to so far.
//	@Description	One that ended stays as it is.
//	@ID				cancelBacktest
//	@Tags			backtests
//	@Param			id	path		string	true	"Workflow ID"
//	@Param			bid	path		string	true	"Backtest ID"
//	@Success		200	{object}	backtestDTO	"As it stands: a running one says it is cancelled once it stopped"
//	@Failure		401	{object}	errorBody	"unauthenticated"
//	@Failure		403	{object}	errorBody	"forbidden"
//	@Failure		404	{object}	errorBody	"not_found"
//	@Security		SessionCookie
//	@Security		APIToken
//	@Security		DeviceToken
//	@Router			/workflows/{id}/backtests/{bid}/cancel [post]
func (s *Server) cancelBacktest(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	b, err := s.backtests.Cancel(ctx, p, domain.WorkflowID(c.Param("id")), domain.BacktestID(c.Param("bid")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toBacktestDTO(b))
}

// listBacktestRuns lists a backtest's runs, newest first, as executions, without item
// samples: get one by its ID among the workflow's executions for those.
//
//	@Summary		List a backtest's runs
//	@Description	Narrowed, when asked, to one outcome, and to a span of simulated time by when each run
//	@Description	started.
//	@ID				listBacktestRuns
//	@Tags			backtests
//	@Param			id		path		string	true	"Workflow ID"
//	@Param			bid		path		string	true	"Backtest ID"
//	@Param			outcome	query		string	false	"Only those that ended so: succeeded, failed, cancelled, or skipped for those in which a node set to skip in backtests was skipped"	Enums(succeeded,failed,cancelled,skipped)
//	@Param			from	query		string	false	"Only those that started at this simulated time or later"	format(date-time)
//	@Param			to		query		string	false	"Only those that started before this simulated time"		format(date-time)
//	@Param			limit	query		int		false	"Page size"	minimum(1)
//	@Param			cursor	query		string	false	"nextCursor of the previous page"
//	@Success		200		{object}	executionPage
//	@Failure		400		{object}	errorBody	"invalid_input"
//	@Failure		401		{object}	errorBody	"unauthenticated"
//	@Failure		404		{object}	errorBody	"not_found"
//	@Security		SessionCookie
//	@Security		APIToken
//	@Router			/workflows/{id}/backtests/{bid}/runs [get]
func (s *Server) listBacktestRuns(ctx context.Context, c *app.RequestContext) {
	f, err := pageFilter(c)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	q := backtests.RunQuery{PageFilter: f, Outcome: c.Query("outcome")}

	for _, bound := range []struct {
		name string
		into *time.Time
	}{{"from", &q.From}, {"to", &q.To}} {
		if raw := c.Query(bound.name); raw != "" {
			if *bound.into, err = time.Parse(time.RFC3339, raw); err != nil {
				s.fail(ctx, c, fmt.Errorf("%w: %s is a time like 2026-06-01T00:00:00Z", domain.ErrInvalidInput, bound.name))
				return
			}
		}
	}

	p, _ := principal(c)

	page, err := s.backtests.Runs(ctx, p, domain.WorkflowID(c.Param("id")), domain.BacktestID(c.Param("bid")), q)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	out := executionPage{Executions: make([]executionDTO, len(page.Items)), NextCursor: page.NextCursor}
	for i, e := range page.Items {
		out.Executions[i] = toExecutionDTO(e, false)
	}

	c.JSON(http.StatusOK, out)
}

// hasBacktests answers 404 where there are no backtests.
func (s *Server) hasBacktests(ctx context.Context, c *app.RequestContext) {
	if s.backtests == nil {
		s.fail(ctx, c, domain.ErrNotFound)
		c.Abort()

		return
	}

	c.Next(ctx)
}
