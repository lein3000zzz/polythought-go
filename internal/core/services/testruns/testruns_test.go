package testruns_test

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/data"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/httpreq"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/logic"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/output"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/telegram"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/trading"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/testruns"
)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

// real records everything that reaches the real ports: a test run must leave it empty.
type real struct {
	mu        sync.Mutex
	orders    []domain.OrderRequest
	cancels   []ports.CancelRequest
	messages  []ports.UserMessage
	asked     []ports.Question
	closed    int
	posts     []string
	requests  []ports.HTTPRequest
	rows      [][]json.RawMessage
	remember  [][]string
	admitted  int
	gathered  int
	claimed   int                // claims let in
	committed int                // claims counted as their orders filled
	executed  []domain.Execution // told of, as listeners hear it
	saved     []domain.Execution
	stored    int
}

func (r *real) add(f func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f()
}

// The real trading service, as the nodes reach it.
type realTrading struct{ r *real }

func (t realTrading) Place(_ context.Context, req domain.OrderRequest) (domain.PlacedOrder, error) {
	t.r.add(func() { t.r.orders = append(t.r.orders, req) })
	return domain.PlacedOrder{OrderRequest: req, ID: "real", Status: domain.OrderFilled}, nil
}

func (t realTrading) PlaceBatch(_ context.Context, reqs []domain.OrderRequest) ([]ports.PlaceResult, error) {
	t.r.add(func() { t.r.orders = append(t.r.orders, reqs...) })
	return nil, nil
}

func (t realTrading) CancelOrders(_ context.Context, c ports.CancelRequest) ([]ports.CancelResult, error) {
	t.r.add(func() { t.r.cancels = append(t.r.cancels, c) })
	return nil, nil
}

func (realTrading) OrderEvents(ctx context.Context, _ domain.WorkflowID) <-chan domain.OrderEvent {
	return make(chan domain.OrderEvent)
}

func (realTrading) Mode(context.Context, domain.WorkflowID) (domain.TradingMode, error) {
	return domain.ModeLive, nil // a live workflow: a test run still trades on paper
}

func (realTrading) Worth(context.Context, domain.UserID, domain.WorkflowID) (decimal.Decimal, error) {
	return d("50000"), nil
}

func (realTrading) Resting(context.Context, domain.WorkflowID) (map[domain.MarketID]decimal.Decimal, error) {
	return map[domain.MarketID]decimal.Decimal{"m1": d("400")}, nil
}

type realBooks struct{}

func (realBooks) Holding(context.Context, domain.HoldingKey) (domain.Holding, error) {
	return domain.Holding{Shares: d("999")}, nil
}

func (realBooks) Holdings(context.Context, domain.WorkflowID) ([]domain.Holding, error) {
	return []domain.Holding{{TokenID: "t1", Shares: d("999")}}, nil
}

func (realBooks) Spent(context.Context, domain.WorkflowID, domain.TradingMode, time.Time) (decimal.Decimal, error) {
	return d("777"), nil
}

type realTelegram struct{ r *real }

func (t realTelegram) MessageUser(_ context.Context, _ domain.UserID, m ports.UserMessage) error {
	t.r.add(func() { t.r.messages = append(t.r.messages, m) })
	return nil
}

func (t realTelegram) AskUser(_ context.Context, _ domain.UserID, q ports.Question) (int, error) {
	t.r.add(func() { t.r.asked = append(t.r.asked, q) })
	return 7, nil
}

func (t realTelegram) CloseQuestion(context.Context, domain.UserID, int, string) error {
	t.r.add(func() { t.r.closed++ })
	return nil
}

func (t realTelegram) RemindQuestion(context.Context, domain.UserID, domain.WorkflowID, int, time.Duration) error {
	return nil
}

type realWebhooks struct{ r *real }

func (w realWebhooks) Post(_ context.Context, url string, _ []byte, _ map[string]string) error {
	w.r.add(func() { w.r.posts = append(w.r.posts, url) })
	return nil
}

type realHTTP struct{ r *real }

func (h realHTTP) Do(_ context.Context, req ports.HTTPRequest) (ports.HTTPResponse, error) {
	h.r.add(func() { h.r.requests = append(h.r.requests, req) })
	return ports.HTTPResponse{Status: 200, Body: []byte(`{"ok":true}`), Header: map[string][]string{"Content-Type": {"application/json"}}}, nil
}

type realDatasets struct{ r *real }

func (realDatasets) Get(_ context.Context, owner domain.UserID, name string) (domain.Dataset, error) {
	return domain.Dataset{ID: "ds", OwnerID: owner, Name: name}, nil
}

func (s realDatasets) Record(_ context.Context, _ domain.Dataset, rows []json.RawMessage) (map[int]error, error) {
	s.r.add(func() { s.r.rows = append(s.r.rows, rows) })
	return nil, nil
}

func (realDatasets) Latest(context.Context, domain.Dataset, string) (domain.DatasetRow, error) {
	return domain.DatasetRow{}, domain.ErrNotFound
}

func (realDatasets) Newest(context.Context, domain.Dataset, int) ([]domain.DatasetRow, error) {
	return nil, nil
}

// realMemory remembers everything already: a real run's Only new passes nothing.
type realMemory struct {
	ports.NodeMemory
	r *real
}

func (m realMemory) Remember(_ context.Context, _ domain.WorkflowID, _ domain.NodeID, keys []string, _, _ time.Time) ([]string, error) {
	m.r.add(func() { m.r.remember = append(m.r.remember, keys) })
	return nil, nil
}

func (m realMemory) Admit(context.Context, domain.WorkflowID, domain.NodeID, string, []string, int, time.Time, time.Time, time.Time) ([]string, error) {
	m.r.add(func() { m.r.admitted++ })
	return nil, nil
}

// AdmitClaims lets in as many as the limit, as if the node remembered nothing.
func (m realMemory) AdmitClaims(_ context.Context, _ domain.ExecutionID, claims []domain.Claim, limit int, _, _ time.Time) ([]domain.ClaimID, error) {
	let := domain.ClaimIDs(claims[:min(limit, len(claims))], "")
	m.r.add(func() { m.r.claimed += len(let) })

	return let, nil
}

func (m realMemory) Commit(context.Context, []domain.ClaimID, time.Time) error {
	m.r.add(func() { m.r.committed++ })
	return nil
}

func (m realMemory) Gather(context.Context, domain.WorkflowID, domain.NodeID, string, string, time.Time, time.Time, time.Time) (int, error) {
	m.r.add(func() { m.r.gathered++ })
	return 0, nil
}

type realStore struct {
	ports.PluginStore
	r *real
}

func (s realStore) Set(context.Context, ports.PluginNode, string, json.RawMessage, int, time.Time) error {
	s.r.add(func() { s.r.stored++ })
	return nil
}

type recorder struct{ r *real }

func (rec recorder) Save(_ context.Context, e domain.Execution) error {
	rec.r.add(func() { rec.r.saved = append(rec.r.saved, e) })
	return nil
}

type listener struct{ r *real }

func (l listener) ExecutionFinished(_ domain.UserID, e domain.Execution) {
	l.r.add(func() { l.r.executed = append(l.r.executed, e) })
}

// The live market a test run reads: one token, asks at 0.40 and 0.45.
type market struct{}

func (market) OrderBooks(_ context.Context, tokens ...domain.TokenID) ([]domain.OrderBook, error) {
	return []domain.OrderBook{{
		MarketID: "m1", TokenID: tokens[0],
		Asks: []domain.Level{{Price: d("0.40"), Size: d("5")}, {Price: d("0.45"), Size: d("100")}},
		Bids: []domain.Level{{Price: d("0.38"), Size: d("100")}},
	}}, nil
}

func (market) TradingRules(context.Context, domain.MarketID) (domain.TradingRules, error) {
	return domain.TradingRules{MarketID: "m1", TickSize: d("0.01"), MinOrderSize: d("1")}, nil
}

func (market) ListMarkets(context.Context, ports.MarketFilter) (ports.Page[domain.Market], error) {
	return ports.Page[domain.Market]{Items: []domain.Market{{ID: "m1", Question: "Will it rain?"}}}, nil
}

func (market) GetMarket(context.Context, domain.MarketID) (domain.Market, error) {
	return domain.Market{ID: "m1", Question: "Will it rain?"}, nil
}

func (market) GetMarketBySlug(context.Context, string) (domain.Market, error) {
	return domain.Market{ID: "m1"}, nil
}

// world is the nodes wired as the server wires them: each acting port wrapped, the real
// one behind it recording what reaches it.
type world struct {
	real     *real
	executor *engine.Executor
	maker    *testruns.Maker
}

func newWorld(t *testing.T) world {
	t.Helper()

	r := &real{}
	util := observability.NoopUtility()
	trades := testruns.Trading{Real: realTrading{r}, Books: realBooks{}}

	registry := engine.NewRegistry()
	require.NoError(t, nodes.Register(registry, nodes.Deps{
		Markets: market{}, OrderBooks: market{}, TradingRules: market{},
		Orders: trades, Books: trades, Accounts: trades, Canceller: trades, Batches: trades, OrderEvents: trades,
		Messenger: testruns.Messenger{Real: realTelegram{r}}, Asker: testruns.Asker{Real: realTelegram{r}},
		Reminder: testruns.Reminder{Real: realTelegram{r}},
		Webhooks: testruns.Webhooks{Real: realWebhooks{r}},
		HTTP:     testruns.HTTP{Real: realHTTP{r}},
		Datasets: testruns.Datasets{Real: realDatasets{r}},
		Memory:   testruns.Memory{Real: realMemory{r: r}},
		Logger:   util.Logger,
	}))

	executor, err := engine.NewExecutor(util, registry, engine.WithRecorder(recorder{r}), engine.WithNotifier(listener{r}))
	require.NoError(t, err)

	maker := testruns.NewMaker(testruns.Reads{
		Books: market{}, Rules: market{}, Markets: market{}, Logger: util.Logger,
		PaperBalance: func() decimal.Decimal { return d("1000") },
	})

	return world{real: r, executor: executor, maker: maker}
}

// everything is a workflow that does all a test run must not: it buys, cancels, messages,
// posts, writes, remembers and waits.
func everything() domain.Workflow {
	main := engine.DefaultPort
	chain := []domain.NodeSpec{
		{ID: "manual", Type: triggers.ManualType},
		{ID: "dedupe", Type: logic.DedupeType, Params: map[string]any{"field": "id"}},
		{ID: "buy", Type: trading.PlaceOrderType, Params: map[string]any{
			"from": trading.FromSettings, "tokenId": "t1", "side": "buy", "price": "0.45", "shares": "10",
		}},
		{ID: "cancel", Type: trading.CancelOrdersType, Params: map[string]any{"which": "all"}},
		{ID: "tell", Type: telegram.SendType, Params: map[string]any{"message": "Bought"}},
		{ID: "hook", Type: output.WebhookType, Params: map[string]any{"url": "https://example.com/hook"}},
		{ID: "post", Type: httpreq.RequestType, Params: map[string]any{
			"method": "POST", "url": "https://example.com/api?key=k", "body": `{"a":1}`,
		}},
		{ID: "get", Type: httpreq.RequestType, Params: map[string]any{"url": "https://example.com/read"}},
		{ID: "record", Type: data.RecordType, Params: map[string]any{"dataset": "log"}},
		{ID: "wait", Type: logic.WaitType, Params: map[string]any{"for": "1h"}},
		{ID: "ask", Type: telegram.AskType, Params: map[string]any{"buttons": []any{"Yes", "No"}}},
		{ID: "after", Type: "output.log"},
	}

	w := domain.Workflow{ID: "wf", OwnerID: "u1", Name: "Everything", Nodes: chain}

	// One after another, but for Cancel orders beside the rest, and after through Yes.
	line := slices.DeleteFunc(slices.Clone(chain[:len(chain)-1]), func(n domain.NodeSpec) bool { return n.ID == "cancel" })
	for i := 1; i < len(line); i++ {
		w.Connections = append(w.Connections, domain.Connection{From: line[i-1].ID, FromPort: main, To: line[i].ID, ToPort: main})
	}

	w.Connections = append(w.Connections,
		domain.Connection{From: "buy", FromPort: main, To: "cancel", ToPort: main},
		domain.Connection{From: "ask", FromPort: "Yes", To: "after", ToPort: main})

	return w
}

func start() engine.Ports {
	return engine.Ports{engine.DefaultPort: {{JSON: map[string]any{"id": "x1"}}}}
}

func TestTestRunChangesNothingReal(t *testing.T) {
	w := newWorld(t)
	sb := w.maker.New(testruns.Run{Workflow: everything(), Answers: map[domain.NodeID]json.RawMessage{"ask": json.RawMessage(`"Yes"`)}})

	res, err := w.executor.Execute(context.Background(), everything(), "manual", start(), engine.KeepSamples(), engine.InSandbox(sb))
	require.NoError(t, err)

	exec := res.Execution
	require.Equal(t, domain.ExecutionSucceeded, exec.Status, exec.Error)

	r := w.real
	assert.Empty(t, r.orders, "no order reaches the trading service")
	assert.Empty(t, r.cancels, "nor does a cancel")
	assert.Empty(t, r.messages, "no Telegram message is sent")
	assert.Empty(t, r.asked, "no question is asked")
	assert.Zero(t, r.closed)
	assert.Empty(t, r.posts, "no webhook is posted")
	require.Len(t, r.requests, 1, "only the request that reads goes out")
	assert.Equal(t, "GET", r.requests[0].Method)
	assert.Empty(t, r.rows, "no dataset row is written")
	assert.Empty(t, r.remember, "the workflow's memory is not touched")
	assert.Empty(t, r.executed, "nobody is told of a test run")

	require.Len(t, r.saved, 1, "it is kept")
	require.NotNil(t, r.saved[0].Test, "as a test run")

	test := exec.Test
	require.NotNil(t, test)

	// Its order filled on its own paper account, against the live book: 5 at 0.40, 5 at 0.45.
	require.Len(t, test.Account.Orders, 1)
	o := test.Account.Orders[0]
	assert.Equal(t, domain.ModePaper, o.Mode, "a live workflow is tested on paper")
	assert.Equal(t, domain.OrderFilled, o.Status, o.Reason)
	assert.Equal(t, domain.NodeID("buy"), o.NodeID)
	assert.True(t, d("1000").Equal(test.Account.StartedWith))
	assert.True(t, d("995.75").Equal(test.Account.Cash), test.Account.Cash.String())
	require.Len(t, test.Account.Holdings, 1)
	assert.True(t, d("10").Equal(test.Account.Holdings[0].Shares))

	kinds := make([]string, len(test.Sent))
	for i, s := range test.Sent {
		kinds[i] = string(s.NodeID) + ":" + s.Kind
	}

	assert.Equal(t, []string{"tell:telegram", "hook:webhook", "post:http", "record:dataset", "ask:question"}, kinds)

	post := test.Sent[slices.IndexFunc(test.Sent, func(s domain.Sent) bool { return s.Kind == domain.SentHTTP })]
	assert.Equal(t, "POST", post.Method)
	assert.JSONEq(t, `{"a":1}`, string(post.Payload))

	hook := test.Sent[slices.IndexFunc(test.Sent, func(s domain.Sent) bool { return s.Kind == domain.SentWebhook })]
	assert.Equal(t, "https://example.com/hook", hook.To)
	assert.True(t, hook.Personal, "a webhook's address is personal")

	notes := map[domain.NodeID]bool{}
	for _, n := range test.Notes {
		notes[n.NodeID] = true
	}

	assert.True(t, notes["wait"], "the wait it did not wait out is noted")
	assert.True(t, notes["ask"], "and the answer it was given")
	assert.True(t, notes["post"], "and the request it did not send")

	assert.Len(t, res.Outputs["after"][engine.DefaultPort], 1, "the answer took the items on through Yes")
}

func TestTestRunStopsAtAQuestionNotAnswered(t *testing.T) {
	w := newWorld(t)
	sb := w.maker.New(testruns.Run{Workflow: everything()})

	res, err := w.executor.Execute(context.Background(), everything(), "manual", start(), engine.InSandbox(sb))
	require.NoError(t, err)

	exec := res.Execution
	assert.Equal(t, domain.ExecutionCancelled, exec.Status)
	assert.Contains(t, exec.Error, `node "ask"`)
	assert.Contains(t, exec.Error, "no answer")

	i := slices.IndexFunc(exec.Runs, func(r domain.NodeRun) bool { return r.NodeID == "ask" })
	require.GreaterOrEqual(t, i, 0)
	assert.Equal(t, domain.NodeRunCancelled, exec.Runs[i].Status)

	assert.Empty(t, w.real.asked, "nothing was asked")
	assert.Empty(t, w.real.executed)
	require.NotNil(t, exec.Test)
	assert.Equal(t, domain.SentQuestion, exec.Test.Sent[len(exec.Test.Sent)-1].Kind, "the question is kept")
}

func TestTestRunAnswerMustBeAButton(t *testing.T) {
	w := newWorld(t)
	sb := w.maker.New(testruns.Run{Workflow: everything(), Answers: map[domain.NodeID]json.RawMessage{"ask": json.RawMessage(`"Maybe"`)}})

	res, err := w.executor.Execute(context.Background(), everything(), "manual", start(), engine.InSandbox(sb))
	require.NoError(t, err)

	assert.Equal(t, domain.ExecutionFailed, res.Execution.Status)
	assert.Contains(t, res.Execution.Error, "none of its buttons")
}

func TestRealRunGoesThrough(t *testing.T) {
	w := newWorld(t)

	// No sandbox: the wrappers hand everything to the real ports, which remember the item
	// already, so Only new passes nothing on.
	res, err := w.executor.Execute(context.Background(), everything(), "manual", start())
	require.NoError(t, err)

	assert.Equal(t, domain.ExecutionSucceeded, res.Execution.Status, res.Execution.Error)
	assert.Len(t, w.real.remember, 1, "the workflow's memory is used")
	assert.Nil(t, res.Execution.Test)
	assert.Len(t, w.real.executed, 1, "a real run is told of")
}

func TestTestRunSeesOnlyItsOwnBooks(t *testing.T) {
	w := newWorld(t)

	main := engine.DefaultPort
	wf := domain.Workflow{ID: "wf", OwnerID: "u1", Nodes: []domain.NodeSpec{
		{ID: "manual", Type: triggers.ManualType},
		{ID: "guard", Type: trading.RiskGuardType, Params: map[string]any{"maxPerDay": "100", "maxPerMarket": "100"}},
		{ID: "buy", Type: trading.PlaceOrderType, Params: map[string]any{
			"from": trading.FromSettings, "tokenId": "t1", "side": "buy", "price": "0.45", "dollars": "20",
		}},
		{ID: "sell", Type: trading.PlaceOrderType, Params: map[string]any{
			"from": trading.FromSettings, "tokenId": "t1", "side": "sell", "price": "0.30", "shares": "999",
		}},
	}, Connections: []domain.Connection{
		{From: "manual", FromPort: main, To: "guard", ToPort: main},
		{From: "guard", FromPort: main, To: "buy", ToPort: main},
		{From: "buy", FromPort: main, To: "sell", ToPort: main},
	}}

	sb := w.maker.New(testruns.Run{Workflow: wf})

	// For real, it spent $777 today and holds 999 shares: the guard would block the copy.
	res, err := w.executor.Execute(context.Background(), wf, "manual", engine.Ports{main: {{JSON: map[string]any{
		"copy": map[string]any{"side": "buy", "marketId": "m1", "price": "0.45", "dollars": "20"},
	}}}}, engine.InSandbox(sb))
	require.NoError(t, err)

	test := res.Execution.Test
	require.NotNil(t, test)
	require.Len(t, test.Account.Orders, 2, res.Execution.Error)
	assert.Equal(t, domain.OrderFilled, test.Account.Orders[0].Status, "the guard saw the test run's books, not the workflow's")

	// The workflow holds 999 shares for real; its test run holds only what it bought.
	sell := test.Account.Orders[1]
	assert.Equal(t, domain.OrderRefused, sell.Status)
	assert.Contains(t, sell.Reason, "not enough shares")
	assert.Empty(t, w.real.orders)
}

func TestPortsOutsideASandboxGoThrough(t *testing.T) {
	r := &real{}
	ctx := context.Background()

	_, err := testruns.Trading{Real: realTrading{r}, Books: realBooks{}}.Place(ctx, domain.OrderRequest{TokenID: "t1"})
	require.NoError(t, err)
	require.NoError(t, testruns.Messenger{Real: realTelegram{r}}.MessageUser(ctx, "u1", ports.UserMessage{HTML: "hi"}))
	require.NoError(t, testruns.Webhooks{Real: realWebhooks{r}}.Post(ctx, "https://x", nil, nil))
	_, err = testruns.HTTP{Real: realHTTP{r}}.Do(ctx, ports.HTTPRequest{Method: "DELETE", URL: "https://x"})
	require.NoError(t, err)
	require.NoError(t, testruns.PluginStore{Real: realStore{r: r}}.Set(ctx, ports.PluginNode{}, "k", json.RawMessage(`1`), 100, time.Now()))

	assert.Len(t, r.orders, 1)
	assert.Len(t, r.messages, 1)
	assert.Len(t, r.posts, 1)
	assert.Len(t, r.requests, 1)
	assert.Equal(t, 1, r.stored)
}

// otherSandbox is a sandbox the ports do not know.
type otherSandbox struct{ ports.Sandbox }

func TestPortsRefuseASandboxTheyDoNotKnow(t *testing.T) {
	r := &real{}
	ctx := ports.WithSandbox(context.Background(), otherSandbox{})

	_, err := testruns.Trading{Real: realTrading{r}}.Place(ctx, domain.OrderRequest{})
	require.ErrorIs(t, err, testruns.ErrUnknownSandbox)
	require.ErrorIs(t, testruns.Messenger{Real: realTelegram{r}}.MessageUser(ctx, "u1", ports.UserMessage{}), testruns.ErrUnknownSandbox)
	_, err = testruns.HTTP{Real: realHTTP{r}}.Do(ctx, ports.HTTPRequest{Method: "GET"})
	require.ErrorIs(t, err, testruns.ErrUnknownSandbox)

	assert.Empty(t, r.orders)
	assert.Empty(t, r.messages)
	assert.Empty(t, r.requests)
}

func TestSandboxPluginStoreIsItsOwn(t *testing.T) {
	r := &real{}
	w := newWorld(t)
	sb := w.maker.New(testruns.Run{Workflow: everything()})
	ctx := ports.WithSandbox(context.Background(), sb)
	store := testruns.PluginStore{Real: realStore{r: r}}
	n := ports.PluginNode{Workflow: "wf", Node: "p", Plugin: "echo"}

	require.NoError(t, store.Set(ctx, n, "b", json.RawMessage(`2`), 100, time.Now()))
	require.NoError(t, store.Set(ctx, n, "a", json.RawMessage(`1`), 100, time.Now()))

	v, ok, err := store.Get(ctx, n, "a")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.JSONEq(t, `1`, string(v))

	keys, err := store.Keys(ctx, n, "", "", 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, keys)

	assert.ErrorIs(t, store.Set(ctx, n, "c", json.RawMessage(`"far too long for the room left"`), 10, time.Now()), domain.ErrStoreFull)
	assert.Zero(t, r.stored, "the plugin's real store is not touched")
}
