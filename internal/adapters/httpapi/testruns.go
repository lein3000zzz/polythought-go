package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/workflows"
)

// testRunRequest asks for a test run: a run that changes nothing real.
type testRunRequest struct {
	// Workflow is the graph to test, not saved, such as the editor's draft; left out tests
	// the workflow as saved. Its name may be left empty.
	Workflow *definitionRequest `json:"workflow,omitempty" validate:"optional"`
	// Trigger is the trigger node to start from; left out means the only one.
	Trigger string `json:"trigger,omitempty" validate:"optional"`
	// Port is the trigger's output the item goes out of; left out, its first.
	Port string `json:"port,omitempty" validate:"optional"`
	// Item is what the trigger would have emitted: one item's fields, or a list of items,
	// held to the fields the trigger emits. Manual and schedule triggers need none, an
	// inbound webhook takes body and query instead, and a Wallet activity trigger may pick
	// a trade instead.
	Item any `json:"item,omitempty" validate:"optional"`
	// Body and Query are the call an inbound webhook trigger runs as if it had.
	Body  any                 `json:"body,omitempty" validate:"optional"`
	Query map[string][]string `json:"query,omitempty" validate:"optional"`
	// Trade picks one of the followed traders' recent trades for a Wallet activity trigger
	// to replay; left out with no item, it replays the latest the trigger would start on.
	Trade *tradePickDTO `json:"trade,omitempty" validate:"optional"`
	// Answers are what to answer the nodes that ask, by node ID: a Telegram question with
	// a button's text, or its index from 0; a Local agent with what your agents would
	// answer. A node that asks with no answer here stops the run there.
	Answers map[string]any `json:"answers,omitempty" validate:"optional"`
} // @name TestRunRequest

// tradePickDTO picks a recent trade of a followed trader.
type tradePickDTO struct {
	// Trader is their address; left out, any trader the trigger follows.
	Trader string `json:"trader,omitempty" validate:"optional"`
	// Key is the trade's, as the trades list gives it; left out, their latest.
	Key string `json:"key,omitempty" validate:"optional"`
} // @name TradePick

func (r testRunRequest) test() (workflows.Test, error) {
	t := workflows.Test{Trigger: domain.NodeID(r.Trigger), Port: r.Port}

	if r.Workflow != nil {
		def := r.Workflow.definition()
		t.Definition = &def
	}

	var err error

	if t.Item, err = rawJSON(r.Item, "item"); err != nil {
		return workflows.Test{}, err
	}

	call, err := runRequest{Body: r.Body, Query: r.Query}.call()
	if err != nil {
		return workflows.Test{}, err
	}

	t.Call = call

	if r.Trade != nil {
		t.Trade = &workflows.TradePick{Trader: domain.WalletAddress(r.Trade.Trader), Key: r.Trade.Key}
	}

	if len(r.Answers) > 0 {
		t.Answers = make(map[domain.NodeID]json.RawMessage, len(r.Answers))

		for node, a := range r.Answers {
			raw, err := rawJSON(a, "answer for "+node)
			if err != nil {
				return workflows.Test{}, err
			}

			t.Answers[domain.NodeID(node)] = raw
		}
	}

	return t, nil
}

// rawJSON is v, as decoded, as JSON again; nothing for nil.
func rawJSON(v any, what string) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}

	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("%w: the %s is not JSON", domain.ErrInvalidInput, what)
	}

	return raw, nil
}

// testRunDTO is what a test run did instead of acting.
type testRunDTO struct {
	// Draft says it ran a graph not saved.
	Draft bool `json:"draft,omitempty" validate:"optional"`
	// Account is the paper account made for it, thrown away after: its orders, and the
	// cash and holdings they left.
	Account testAccountDTO `json:"account"`
	// Sent is what it would have sent, in order, kept instead.
	Sent []sentDTO `json:"sent"`
	// Notes say where it went otherwise than a real run would, node by node.
	Notes []testNoteDTO `json:"notes"`
	// BacktestID is the backtest it is a run of; absent for a test run. A backtest's runs
	// share one paper account: account is it as this run left it, its orders those placed
	// or changed since the run before, the past's fills between runs included.
	BacktestID string `json:"backtestId,omitempty" validate:"optional"`
} // @name TestRun

type testAccountDTO struct {
	StartedWith string       `json:"startedWith"`
	Cash        string       `json:"cash"`
	Orders      []orderDTO   `json:"orders"`
	Holdings    []holdingDTO `json:"holdings"`
} // @name TestAccount

// sentDTO is something a test run would have sent.
type sentDTO struct {
	NodeID string `json:"nodeId"`
	// Kind is what it is: a Telegram message or question, a webhook's POST, an HTTP
	// request that could change something, rows for a dataset, or a task for your agents.
	Kind string `json:"kind" enums:"telegram,question,webhook,http,dataset,agentTask"`
	// To is where it would have gone: an address, a dataset, your Telegram.
	To string `json:"to"`
	// Method is an HTTP request's.
	Method string `json:"method,omitempty" validate:"optional"`
	// Headers name the headers it would have sent; their values are not kept.
	Headers []string `json:"headers,omitempty" validate:"optional"`
	// Payload is all it would have sent: a message, a body, rows.
	Payload any       `json:"payload,omitempty" validate:"optional"`
	At      time.Time `json:"at" format:"date-time"`
} // @name SentItem

type testNoteDTO struct {
	NodeID string `json:"nodeId"`
	Text   string `json:"text"`
} // @name TestNote

func toTestRunDTO(t *domain.TestRun) *testRunDTO {
	if t == nil {
		return nil
	}

	out := &testRunDTO{
		Draft: t.Draft,
		Account: testAccountDTO{
			StartedWith: t.Account.StartedWith.String(), Cash: t.Account.Cash.String(),
			Orders: make([]orderDTO, len(t.Account.Orders)), Holdings: make([]holdingDTO, len(t.Account.Holdings)),
		},
		Sent: make([]sentDTO, len(t.Sent)), Notes: make([]testNoteDTO, len(t.Notes)), BacktestID: string(t.Backtest),
	}

	for i, o := range t.Account.Orders {
		out.Account.Orders[i] = toOrderDTO(o)
	}

	for i, h := range t.Account.Holdings {
		out.Account.Holdings[i] = toHoldingDTO(h)
	}

	for i, s := range t.Sent {
		out.Sent[i] = sentDTO{
			NodeID: string(s.NodeID), Kind: s.Kind, To: s.To, Method: s.Method, Headers: s.Headers,
			Payload: anyJSON(s.Payload), At: s.At,
		}
	}

	for i, n := range t.Notes {
		out.Notes[i] = testNoteDTO{NodeID: string(n.NodeID), Text: n.Text}
	}

	return out
}

// anyJSON decodes kept JSON for a response, numbers as written.
func anyJSON(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var v any
	if err := dec.Decode(&v); err != nil {
		return nil
	}

	return v
}

// testWorkflow runs a workflow, as saved or as the draft given, once as a test that
// changes nothing real, and waits for it to finish.
//
//	@Summary		Test a workflow
//	@Description	Runs it once from one of its triggers with the item given, changing nothing real. Its orders
//	@Description	go to a paper account made for the run, filled against the live book, even where the workflow
//	@Description	trades live. Telegram messages, webhooks, HTTP requests other than GET, HEAD and OPTIONS, and
//	@Description	dataset rows are kept on the run instead of sent. What its nodes remember is the run's own. A
//	@Description	Wait ends at once, and a question takes the answer given, or stops the run there. It is kept
//	@Description	apart from the workflow's executions, a short while.
//	@ID				testWorkflow
//	@Tags			executions
//	@Param			id		path		string			true	"Workflow ID"
//	@Param			body	body		testRunRequest	true	"What to test, from which trigger, with what"
//	@Success		200		{object}	executionDTO	"The run, with what it did instead of acting under test"
//	@Failure		400		{object}	errorBody		"invalid_input or invalid_workflow"
//	@Failure		401		{object}	errorBody		"unauthenticated"
//	@Failure		403		{object}	errorBody		"forbidden"
//	@Failure		404		{object}	errorBody		"not_found"
//	@Failure		429		{object}	errorBody		"rate_limited: past the test runs a user may start in an hour"
//	@Security		SessionCookie
//	@Security		APIToken
//	@Router			/workflows/{id}/test-runs [post]
func (s *Server) testWorkflow(ctx context.Context, c *app.RequestContext) {
	var req testRunRequest

	if len(c.Request.Body()) > 0 {
		if err := decodeJSON(c, &req); err != nil {
			s.fail(ctx, c, err)
			return
		}
	}

	t, err := req.test()
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	p, _ := principal(c)

	exec, err := s.workflows.TestRun(ctx, p, domain.WorkflowID(c.Param("id")), t)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toExecutionDTO(exec, true))
}

// listTestRuns lists a workflow's test runs, newest first, without item samples.
//
//	@Summary	List test runs
//	@ID			listTestRuns
//	@Tags		executions
//	@Param		id		path		string	true	"Workflow ID"
//	@Param		limit	query		int		false	"Page size"	minimum(1)
//	@Param		cursor	query		string	false	"nextCursor of the previous page"
//	@Success	200		{object}	executionPage
//	@Failure	400		{object}	errorBody	"invalid_input"
//	@Failure	401		{object}	errorBody	"unauthenticated"
//	@Failure	404		{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id}/test-runs [get]
func (s *Server) listTestRuns(ctx context.Context, c *app.RequestContext) {
	f, err := pageFilter(c)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	p, _ := principal(c)

	page, err := s.workflows.TestRuns(ctx, p, domain.WorkflowID(c.Param("id")), f)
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

// testTradesRequest asks for the recent trades a Wallet activity trigger could replay.
type testTradesRequest struct {
	// Workflow is the graph, not saved, whose trigger to read; left out, the saved one's.
	Workflow *definitionRequest `json:"workflow,omitempty" validate:"optional"`
	// Trigger is the Wallet activity trigger; left out means the only trigger.
	Trigger string `json:"trigger,omitempty" validate:"optional"`
	// Trader narrows them to one followed trader's, by address.
	Trader string `json:"trader,omitempty" validate:"optional"`
} // @name TestTradesRequest

// testTradeDTO is a followed trader's recent trade, as Wallet activity would have started
// the workflow on it.
type testTradeDTO struct {
	// Key picks it for a test run.
	Key         string    `json:"key"`
	Trader      string    `json:"trader"`
	TraderLabel string    `json:"traderLabel"`
	TraderName  string    `json:"traderName,omitempty" validate:"optional"`
	Side        string    `json:"side" enums:"buy,sell"`
	TokenID     string    `json:"tokenId"`
	MarketID    string    `json:"marketId,omitempty" validate:"optional"`
	Question    string    `json:"question,omitempty" validate:"optional"`
	Outcome     string    `json:"outcome,omitempty" validate:"optional"`
	Shares      string    `json:"shares"`
	Price       string    `json:"price"`
	Dollars     string    `json:"dollars"`
	At          time.Time `json:"at" format:"date-time"`
	// Skip says why the trigger would have skipped it; a test run replays it all the same.
	Skip string `json:"skip,omitempty" validate:"optional"`
	// Item is the item the trigger would have started the workflow with.
	Item map[string]any `json:"item"`
} // @name TestTrade

type testTradeList struct {
	Trades []testTradeDTO `json:"trades"`
} // @name TestTradeList

// listTestTrades lists the recent trades of the traders a Wallet activity trigger
// follows, newest first, read from Polymarket as the trigger would have seen them.
//
//	@Summary	Recent trades to test with
//	@ID			listTestTrades
//	@Tags		executions
//	@Param		id		path		string				true	"Workflow ID"
//	@Param		body	body		testTradesRequest	true	"Which trigger, of which graph"
//	@Success	200		{object}	testTradeList
//	@Failure	400		{object}	errorBody	"invalid_input or invalid_workflow"
//	@Failure	401		{object}	errorBody	"unauthenticated"
//	@Failure	404		{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id}/test-runs/trades [post]
func (s *Server) listTestTrades(ctx context.Context, c *app.RequestContext) {
	var req testTradesRequest

	if len(c.Request.Body()) > 0 {
		if err := decodeJSON(c, &req); err != nil {
			s.fail(ctx, c, err)
			return
		}
	}

	var def *workflows.Definition

	if req.Workflow != nil {
		d := req.Workflow.definition()
		def = &d
	}

	p, _ := principal(c)

	trades, err := s.workflows.TestTrades(ctx, p, domain.WorkflowID(c.Param("id")), def, domain.NodeID(req.Trigger),
		domain.WalletAddress(req.Trader))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	out := testTradeList{Trades: make([]testTradeDTO, len(trades))}

	for i, t := range trades {
		out.Trades[i] = testTradeDTO{
			Key: t.Key, Trader: string(t.Trade.Wallet), TraderLabel: t.Label, TraderName: t.Trade.Name,
			Side: string(t.Trade.Side), TokenID: string(t.Trade.TokenID), MarketID: string(t.Trade.MarketID),
			Question: t.Trade.Title, Outcome: t.Trade.Outcome, Shares: t.Trade.Shares.String(), Price: t.Trade.Price.String(),
			Dollars: t.Trade.Dollars.String(), At: t.Trade.At, Skip: t.Skip, Item: itemOf(t.Item),
		}
	}

	c.JSON(http.StatusOK, out)
}

// itemOf is an item as its JSON reads back, as samples are: decimals as text, times in
// RFC 3339.
func itemOf(item map[string]any) map[string]any {
	raw, err := json.Marshal(item)
	if err != nil {
		return nil
	}

	return itemJSON(raw)
}
