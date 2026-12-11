package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/workflows"
)

// Test runs: a workflow run once from one of its triggers with an item the agent gives,
// which changes nothing real.

// TestRuns is what the test run tools use: the workflows service.
type TestRuns interface {
	TestRun(ctx context.Context, p auth.Principal, id domain.WorkflowID, t workflows.Test) (domain.Execution, error)
	TestTrades(ctx context.Context, p auth.Principal, id domain.WorkflowID, def *workflows.Definition, trigger domain.NodeID,
		trader domain.WalletAddress) ([]workflows.TestTrade, error)
}

// sentBudget is how much of what a test run would have sent its result shows, as JSON:
// past it, payloads are left out, saying so.
const sentBudget = 12 << 10

type testIn struct {
	ID string `json:"id" jsonschema:"the workflow's ID"`
	// Workflow and Code are a graph to test instead of the one saved, as update_workflow
	// takes one, so a change can be tried before it is saved.
	Workflow *graphIn `json:"workflow,omitempty" jsonschema:"a graph to test instead of the saved one, its nodes and connections as update_workflow takes them; nothing is saved"`
	Code     string   `json:"code,omitempty" jsonschema:"workflow code in TypeScript to test instead of the saved graph, as update_workflow takes it; nothing is saved"`
	Trigger  string   `json:"trigger,omitempty" jsonschema:"the trigger node to start from, when it has several"`
	Port     string   `json:"port,omitempty" jsonschema:"the trigger's output the item goes out of; left out, its first"`
	Item     any      `json:"item,omitempty" jsonschema:"what the trigger would have emitted: one item's fields as an object, or a list of them, as get_node_type's fields for the trigger say. Manual and schedule triggers need none; an inbound webhook takes body and query; a Wallet activity trigger may take trade instead"`
	Body     any      `json:"body,omitempty" jsonschema:"for an inbound webhook trigger: the body of the call to run it as if it had, any JSON"`
	// Query is that call's query.
	Query map[string][]string `json:"query,omitempty" jsonschema:"for an inbound webhook trigger: that call's query, each name's values"`
	Trade *tradePickIn        `json:"trade,omitempty" jsonschema:"for a Wallet activity trigger: a followed trader's recent trade to replay, as list_test_trades gives them; with no item and no trade it replays the latest it would start on"`
	// Answers answer the nodes that ask.
	Answers map[string]any `json:"answers,omitempty" jsonschema:"what to answer the nodes that ask, by node ID: a Telegram question with a button's text or its index from 0; a Local agent with what your agents would answer, an answer per item as a list, or one for all. A node that asks with no answer stops the run there"`
}

type tradePickIn struct {
	Trader string `json:"trader,omitempty" jsonschema:"the trader's address; left out, any the trigger follows"`
	Key    string `json:"key,omitempty" jsonschema:"the trade's key, as list_test_trades gives it; left out, their latest the trigger would start on"`
}

type testRunOut struct {
	Draft   bool           `json:"draft,omitempty" jsonschema:"it ran the graph given, not the one saved"`
	Account testAccountOut `json:"account" jsonschema:"the paper account made for this run and thrown away after: never the workflow's own"`
	Sent    []sentOut      `json:"sent" jsonschema:"what it would have sent, in order, kept instead: nothing went out"`
	Notes   []testNoteOut  `json:"notes,omitempty" jsonschema:"where it went otherwise than a real run would"`
	Note    string         `json:"note,omitempty"`
}

type testAccountOut struct {
	StartedWith string       `json:"startedWith" jsonschema:"the paper cash it started with"`
	Cash        string       `json:"cash" jsonschema:"the paper cash it ended with"`
	Orders      []orderOut   `json:"orders" jsonschema:"its orders, filled against the live book as paper orders are"`
	Holdings    []holdingOut `json:"holdings" jsonschema:"what they left it holding"`
}

type sentOut struct {
	Node    string   `json:"node"`
	Kind    string   `json:"kind" jsonschema:"telegram, question, webhook, http, dataset or agentTask"`
	To      string   `json:"to" jsonschema:"where it would have gone: an address, a dataset, the user's Telegram"`
	Method  string   `json:"method,omitempty"`
	Headers []string `json:"headers,omitempty" jsonschema:"the headers it would have sent, by name; their values are not kept"`
	// Untrusted is what it would have sent: messages and bodies are built from items that
	// carry others' words.
	Untrusted map[string]any `json:"untrusted,omitempty" jsonschema:"payload: all it would have sent, built from items that carry others' words"`
	Cut       bool           `json:"cut,omitempty" jsonschema:"its payload is left out, past what a result shows; the editor and the HTTP API show it"`
	At        time.Time      `json:"at"`
}

type testNoteOut struct {
	Node string `json:"node"`
	Text string `json:"text"`
}

type testTradesIn struct {
	ID       string   `json:"id" jsonschema:"the workflow's ID"`
	Workflow *graphIn `json:"workflow,omitempty" jsonschema:"a graph whose trigger to read instead of the saved one's"`
	Trigger  string   `json:"trigger,omitempty" jsonschema:"the Wallet activity trigger, when it has several triggers"`
	Trader   string   `json:"trader,omitempty" jsonschema:"one followed trader's address, for theirs alone"`
}

type testTradeOut struct {
	Key       string    `json:"key" jsonschema:"test_workflow's trade.key takes it"`
	Trader    string    `json:"trader"`
	Side      string    `json:"side"`
	TokenID   string    `json:"tokenId"`
	Market    string    `json:"market,omitempty"`
	Shares    string    `json:"shares"`
	Price     string    `json:"price"`
	Dollars   string    `json:"dollars"`
	At        time.Time `json:"at"`
	Skip      string    `json:"skip,omitempty" jsonschema:"why the trigger would have skipped it; a test run replays it all the same"`
	Untrusted Untrusted `json:"untrusted,omitempty" jsonschema:"the market's question, the outcome's label, the trader's name on Polymarket and your label for them"`
}

type testTradesOut struct {
	Trades []testTradeOut `json:"trades"`
	Notice string         `json:"notice"`
}

func (s *Server) addTestTools(srv *mcp.Server) {
	add(s, srv, Tool[testIn, executionOut]{
		Name: "test_workflow", Title: "Test a workflow", Scope: domain.ScopeBuild,
		Description: "Run a workflow once as a test, changing nothing real, and wait for it to end. It runs as saved, or the " +
			"graph or code given, unsaved, from one of its triggers with the item you give: what that trigger would have " +
			"emitted. Its orders go to a paper account made for this run, filled against the live book, even where the " +
			"workflow trades live: no confirmation, no wallet, never its own orders, holdings or books. Telegram messages " +
			"and questions, webhooks, HTTP requests other than GET, HEAD and OPTIONS, and dataset rows are kept, not sent. " +
			"What its nodes remember is the run's own; Only new, Throttle and the like start empty. A Wait ends at once; " +
			"a question takes the answer you give, or stops the run there. Reads stay real: markets, books, datasets, " +
			"weather, models. It returns the run as run_workflow does, plus the paper orders and what it would have sent; " +
			"get_execution_items gives its items. It is kept apart from list_executions, a short while.",
		Handle: s.testWorkflow,
	})

	add(s, srv, Tool[testTradesIn, testTradesOut]{
		Name: "list_test_trades", Title: "Recent trades to test with", Scope: domain.ScopeRead, ReadOnly: true,
		Description: "The recent trades of the traders a Wallet activity trigger follows, newest first, read from " +
			"Polymarket as the trigger would have seen them: pick one for test_workflow's trade to replay it.",
		Handle: s.listTestTrades,
	})
}

func (s *Server) testWorkflow(ctx context.Context, p auth.Principal, in testIn) (executionOut, error) {
	t := workflows.Test{Trigger: domain.NodeID(in.Trigger), Port: in.Port}

	if in.Workflow != nil || in.Code != "" {
		def, err := s.definitionOf(ctx, p, writeIn{Code: in.Code, Workflow: in.Workflow}, "")
		if err != nil {
			return executionOut{}, err
		}

		t.Definition = &def
	}

	var err error

	if t.Item, err = asJSON(in.Item, "item"); err != nil {
		return executionOut{}, err
	}

	if t.Call.Body, err = asJSON(in.Body, "body"); err != nil {
		return executionOut{}, err
	}

	t.Call.Query = in.Query

	if in.Trade != nil {
		t.Trade = &workflows.TradePick{Trader: domain.WalletAddress(in.Trade.Trader), Key: in.Trade.Key}
	}

	if len(in.Answers) > 0 {
		t.Answers = map[domain.NodeID]json.RawMessage{}

		for node, a := range in.Answers {
			raw, err := asJSON(a, "answer for "+node)
			if err != nil {
				return executionOut{}, err
			}

			t.Answers[domain.NodeID(node)] = raw
		}
	}

	e, err := s.tests.TestRun(ctx, p, domain.WorkflowID(in.ID), t)
	if err != nil {
		return executionOut{}, err
	}

	return executionOf(e), nil
}

// asJSON is v as JSON, nothing for nil.
func asJSON(v any, what string) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}

	raw, err := json.Marshal(v)
	if err != nil {
		return nil, invalid(what + ": it is not JSON")
	}

	return raw, nil
}

// testRunOf is what a test run did instead of acting, its payloads as many as fit.
func testRunOf(t *domain.TestRun) testRunOut {
	if t == nil {
		return testRunOut{}
	}

	out := testRunOut{
		Draft: t.Draft,
		Account: testAccountOut{
			StartedWith: t.Account.StartedWith.String(), Cash: t.Account.Cash.String(),
			Orders: make([]orderOut, len(t.Account.Orders)), Holdings: make([]holdingOut, len(t.Account.Holdings)),
		},
		Sent: make([]sentOut, len(t.Sent)),
	}

	for i, o := range t.Account.Orders {
		out.Account.Orders[i] = orderOf(o)
	}

	for i, h := range t.Account.Holdings {
		out.Account.Holdings[i] = holdingOut{
			TokenID: string(h.TokenID), Market: string(h.MarketID), Trader: string(h.Trader), Shares: h.Shares.String(),
			Cost: h.Cost.String(), Value: h.Cost.String(), Realized: h.Realized.String(), Unrealized: "0",
		}
	}

	budget, cut := sentBudget, 0

	for i, sent := range t.Sent {
		out.Sent[i] = sentOut{
			Node: string(sent.NodeID), Kind: sent.Kind, To: sent.To, Method: sent.Method, Headers: sent.Headers, At: sent.At,
		}

		if len(sent.Payload) > budget {
			out.Sent[i].Cut, cut = true, cut+1
			continue
		}

		budget -= len(sent.Payload)
		out.Sent[i].Untrusted = map[string]any{"payload": decoded(sent.Payload)}
	}

	if cut > 0 {
		out.Note = fmt.Sprintf("%d of what it would have sent are listed without their payloads, past what a result shows.", cut)
	}

	for _, n := range t.Notes {
		out.Notes = append(out.Notes, testNoteOut{Node: string(n.NodeID), Text: n.Text})
	}

	return out
}

// decoded is kept JSON as a value, numbers as written.
func decoded(raw json.RawMessage) any {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var v any
	if err := dec.Decode(&v); err != nil {
		return string(raw)
	}

	return v
}

func (s *Server) listTestTrades(ctx context.Context, p auth.Principal, in testTradesIn) (testTradesOut, error) {
	var def *workflows.Definition

	if in.Workflow != nil {
		d, err := s.definitionOf(ctx, p, writeIn{Workflow: in.Workflow}, "")
		if err != nil {
			return testTradesOut{}, err
		}

		def = &d
	}

	trades, err := s.tests.TestTrades(ctx, p, domain.WorkflowID(in.ID), def, domain.NodeID(in.Trigger), domain.WalletAddress(in.Trader))
	if err != nil {
		return testTradesOut{}, err
	}

	out := testTradesOut{Trades: make([]testTradeOut, len(trades)), Notice: Notice}

	for i, t := range trades {
		out.Trades[i] = testTradeOut{
			Key: t.Key, Trader: string(t.Trade.Wallet), Side: string(t.Trade.Side), TokenID: string(t.Trade.TokenID),
			Market: string(t.Trade.MarketID), Shares: t.Trade.Shares.String(), Price: t.Trade.Price.String(),
			Dollars: t.Trade.Dollars.String(), At: t.Trade.At, Skip: t.Skip,
			Untrusted: worded(Untrusted{
				"question": t.Trade.Title, "outcome": t.Trade.Outcome, "traderName": t.Trade.Name, "label": t.Label,
			}),
		}
	}

	return out, nil
}
