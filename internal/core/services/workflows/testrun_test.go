package workflows_test

import (
	"context"
	"encoding/json"
	neturl "net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/output"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/workflows"
	portsmocks "github.com/lein3000zzz/polythought-go/internal/mocks/ports"
	workflowsmocks "github.com/lein3000zzz/polythought-go/internal/mocks/workflows"
)

// sandboxes records the sandboxes test runs asked for.
type sandboxes struct {
	made []made
}

type made struct {
	workflow domain.Workflow
	draft    bool
	answers  map[domain.NodeID]json.RawMessage
	personal []string
	sb       *noteBox
}

// noteBox is a sandbox that keeps notes, which is all the service gives it.
type noteBox struct {
	ports.Sandbox
	notes []string
}

func (n *noteBox) Note(_ domain.NodeID, text string) { n.notes = append(n.notes, text) }

func (s *sandboxes) make(r workflows.SandboxRun) ports.Sandbox {
	sb := &noteBox{}
	s.made = append(s.made, made{workflow: r.Workflow, draft: r.Draft, answers: r.Answers, personal: r.Personal, sb: sb})

	return sb
}

// recent are the followed traders' trades the Data API has.
type recent map[domain.WalletAddress][]domain.TraderTrade

func (r recent) Recent(_ context.Context, w domain.WalletAddress, _ int) ([]domain.TraderTrade, error) {
	return r[w], nil
}

const (
	alex = domain.WalletAddress("0x1111111111111111111111111111111111111111")
	bo   = domain.WalletAddress("0x2222222222222222222222222222222222222222")
)

func testTypes(t *testing.T) engine.Catalog {
	t.Helper()

	reg := engine.NewRegistry()
	require.NoError(t, reg.RegisterTrigger(triggers.Manual{}))
	require.NoError(t, reg.RegisterTrigger(triggers.NewSchedule(time.Second)))
	require.NoError(t, reg.RegisterTrigger(triggers.NewWebhook(nil)))
	require.NoError(t, reg.RegisterTrigger(triggers.NewMarket(nil, time.Second)))
	require.NoError(t, reg.RegisterTrigger(triggers.NewWalletActivity(nil, logging.Noop(), time.Now, nil)))
	require.NoError(t, reg.RegisterNode(output.NewLog(logging.Noop())))

	return reg
}

// withTests is a service that tests workflows, one trading live where it trades.
func withTests(t *testing.T, perHour int, trades recent) (*workflows.Service, deps, *sandboxes, *holder) {
	t.Helper()

	d := deps{
		repo:       portsmocks.NewMockWorkflowRepository(t),
		executions: portsmocks.NewMockExecutionRepository(t),
		validator:  workflowsmocks.NewMockValidator(t),
		executor:   workflowsmocks.NewMockExecutor(t),
		supervisor: workflowsmocks.NewMockSupervisor(t),
	}
	d.validator.EXPECT().Validate(mock.Anything, mock.Anything).Return(nil).Maybe()

	boxes, h := &sandboxes{}, &holder{}

	svc := workflows.New(d.repo, d.executions, d.validator, d.executor, d.supervisor, logging.Noop(),
		workflows.WithClock(func() time.Time { return now }), workflows.WithLimits(workflows.DefaultLimits()),
		workflows.WithTradeScope(func(context.Context, domain.Workflow) (domain.Scope, error) { return domain.ScopeLive, nil }),
		workflows.WithConfirmations(h),
		workflows.WithPersonal(func(nodeType string) []string {
			if nodeType == "output.webhook" {
				return []string{"url"}
			}

			return nil
		}),
		workflows.WithTestRuns(workflows.TestRuns{
			Sandbox: boxes.make, Types: testTypes(t), Trades: trades,
			PerHour: func() int { return perHour },
		}))

	return svc, d, boxes, h
}

func flowOf(nodes ...domain.NodeSpec) domain.Workflow {
	w := stored
	w.Nodes = nodes

	return w
}

var buildOnly = auth.Principal{User: domain.User{ID: "u-1"}, GrantID: "g-1", Scopes: []domain.Scope{domain.ScopeRead, domain.ScopeBuild}}

func TestTestRun(t *testing.T) {
	manual := flowOf(domain.NodeSpec{ID: "manual", Type: triggers.ManualType}, domain.NodeSpec{ID: "log", Type: "output.log"})
	market := flowOf(domain.NodeSpec{ID: "trades", Type: triggers.MarketType})
	hooked := flowOf(domain.NodeSpec{ID: "hook", Type: triggers.WebhookType})
	two := flowOf(domain.NodeSpec{ID: "m1", Type: triggers.ManualType}, domain.NodeSpec{ID: "every", Type: triggers.ScheduleType})
	wallet := flowOf(domain.NodeSpec{ID: "wallet", Type: triggers.WalletActivityType, Params: map[string]any{
		"traders": []any{
			map[string]any{"label": "Alex", "address": string(alex)},
			map[string]any{"label": "Bo", "address": string(bo), "on": false},
		},
		"sides": []any{"buy"},
	}})

	trade := func(w domain.WalletAddress, side domain.Side, tx string, at time.Time) domain.TraderTrade {
		return domain.TraderTrade{
			Wallet: w, TxHash: tx, TokenID: "t1", MarketID: "m1", Title: "Will it rain?", Outcome: "Yes", Side: side,
			Shares: decimal.RequireFromString("10"), Price: decimal.RequireFromString("0.42"),
			Dollars: decimal.RequireFromString("4.2"), Fills: 1, At: at,
		}
	}

	trades := recent{
		alex: {trade(alex, domain.SideSell, "0xsell", now.Add(-time.Minute)), trade(alex, domain.SideBuy, "0xbuy", now.Add(-time.Hour))},
		bo:   {trade(bo, domain.SideBuy, "0xbo", now)},
	}

	tests := []struct {
		name        string
		workflow    domain.Workflow
		test        workflows.Test
		wantTrigger domain.NodeID
		wantOutput  func(t *testing.T, out engine.Ports)
		wantNotes   []string
		wantErr     error
		wantSays    string
	}{
		{
			name: "a manual trigger needs no item", workflow: manual, wantTrigger: "manual",
			wantOutput: func(t *testing.T, out engine.Ports) { assert.Equal(t, triggers.ManualOutput(), out) },
		},
		{
			name: "market activity takes the item given, held to its fields", workflow: market, wantTrigger: "trades",
			test: workflows.Test{Item: json.RawMessage(`{"kind":"trade","marketId":"m1","tokenId":"t1","side":"buy","price":0.42,"size":"10","at":"2026-10-08T12:00:00Z","txHash":"0x1"}`)},
			wantOutput: func(t *testing.T, out engine.Ports) {
				require.Len(t, out[engine.DefaultPort], 1)
				assert.Equal(t, "0.42", out[engine.DefaultPort][0].JSON["price"], "a decimal given as a number is kept exact")
			},
		},
		{
			name: "a list of items", workflow: market, wantTrigger: "trades",
			test:       workflows.Test{Item: json.RawMessage(`[{"kind":"tick","marketId":"m1","tokenId":"t1","tickSize":"0.01","at":"2026-10-08T12:00:00Z"},{"kind":"tick","marketId":"m1","tokenId":"t2","tickSize":"0.01","at":"2026-10-08T12:00:00Z"}]`)},
			wantOutput: func(t *testing.T, out engine.Ports) { assert.Len(t, out[engine.DefaultPort], 2) },
		},
		{
			name: "market activity without an item is refused", workflow: market,
			wantErr: domain.ErrInvalidInput, wantSays: "give the item it would start with",
		},
		{
			name: "an item of the wrong shape is refused", workflow: market,
			test:    workflows.Test{Item: json.RawMessage(`{"kind":"trade","price":"high"}`)},
			wantErr: domain.ErrInvalidInput, wantSays: "item 1 is not what",
		},
		{
			name: "an item that is not an object", workflow: market, test: workflows.Test{Item: json.RawMessage(`42`)},
			wantErr: domain.ErrInvalidInput,
		},
		{
			name: "an inbound webhook takes a body and a query", workflow: hooked, wantTrigger: "hook",
			test: workflows.Test{Call: workflows.Call{Body: json.RawMessage(`{"a":1}`), Query: map[string][]string{"q": {"x"}}}},
			wantOutput: func(t *testing.T, out engine.Ports) {
				item := out[engine.DefaultPort][0].JSON
				assert.Equal(t, map[string]any{"a": json.Number("1")}, item["body"])
				assert.Equal(t, map[string]any{"q": "x"}, item["query"])
			},
		},
		{
			name: "only an inbound webhook takes a body", workflow: manual,
			test:    workflows.Test{Call: workflows.Call{Body: json.RawMessage(`{"a":1}`)}},
			wantErr: domain.ErrInvalidInput, wantSays: "not an inbound webhook trigger",
		},
		{name: "several triggers need a name", workflow: two, wantErr: domain.ErrInvalidInput, wantSays: "several triggers"},
		{
			name: "a schedule fires as if its time had come", workflow: two, test: workflows.Test{Trigger: "every"},
			wantTrigger: "every",
			wantOutput: func(t *testing.T, out engine.Ports) {
				assert.Equal(t, now, out[engine.DefaultPort][0].JSON["firedAt"])
			},
		},
		{
			name: "a node that is not a trigger", workflow: manual, test: workflows.Test{Trigger: "log"},
			wantErr: domain.ErrInvalidInput, wantSays: "not a trigger",
		},
		{
			name: "an answer for a node it does not have", workflow: manual,
			test:    workflows.Test{Answers: map[domain.NodeID]json.RawMessage{"nope": json.RawMessage(`"Yes"`)}},
			wantErr: domain.ErrInvalidInput, wantSays: `"nope"`,
		},
		{
			name: "wallet activity replays the latest trade it would start on", workflow: wallet, wantTrigger: "wallet",
			wantOutput: func(t *testing.T, out engine.Ports) {
				item := out[engine.DefaultPort][0].JSON
				assert.Equal(t, "0xbuy", item["txHash"], "the later sell is of a side it does not follow, and Bo's row is off")
				assert.Equal(t, "Alex", item["trader"].(map[string]any)["label"])
			},
			wantNotes: []string{"Replayed Alex's buy of 10 shares at 0.42"},
		},
		{
			name: "or the trade picked, though it would have skipped it", workflow: wallet, wantTrigger: "wallet",
			test: workflows.Test{Trade: &workflows.TradePick{Key: triggers.TradeKey(trades[alex][0])}},
			wantOutput: func(t *testing.T, out engine.Ports) {
				assert.Equal(t, "0xsell", out[engine.DefaultPort][0].JSON["txHash"])
			},
			wantNotes: []string{"Replayed Alex's sell", "Wallet activity would have skipped this trade: it follows no sells"},
		},
		{
			name: "not a trader it follows", workflow: wallet, test: workflows.Test{Trade: &workflows.TradePick{Trader: bo}},
			wantErr: domain.ErrInvalidInput, wantSays: "follows no trader",
		},
		{
			name: "a trade pick is for wallet activity", workflow: manual, test: workflows.Test{Trade: &workflows.TradePick{}},
			wantErr: domain.ErrInvalidInput, wantSays: "not a Wallet activity trigger",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, d, boxes, h := withTests(t, 0, trades)
			d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(tt.workflow, nil)

			if tt.wantErr == nil {
				d.executor.EXPECT().Execute(mock.Anything, tt.workflow, tt.wantTrigger, mock.Anything, mock.Anything).
					RunAndReturn(func(_ context.Context, _ domain.Workflow, _ domain.NodeID, out engine.Ports, opts ...engine.ExecuteOption) (engine.Result, error) {
						assert.Len(t, opts, 3, "samples kept, who ran it, and in a sandbox")
						tt.wantOutput(t, out)

						return engine.Result{Execution: domain.Execution{ID: "ex-1", Status: domain.ExecutionSucceeded, Test: &domain.TestRun{}}}, nil
					})
			}

			// An agent with no trading scope tests a workflow that trades live: no
			// confirmation is asked.
			exec, err := svc.TestRun(context.Background(), buildOnly, "wf-1", tt.test)

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Contains(t, err.Error(), tt.wantSays)
				assert.Empty(t, boxes.made, "nothing ran")

				return
			}

			require.NoError(t, err)
			assert.Equal(t, domain.ExecutionID("ex-1"), exec.ID)
			assert.Empty(t, h.kinds, "nothing waits for the user")
			require.Len(t, boxes.made, 1)
			assert.False(t, boxes.made[0].draft)

			for _, want := range tt.wantNotes {
				assert.True(t, containsText(boxes.made[0].sb.notes, want), "notes %q want %q", boxes.made[0].sb.notes, want)
			}
		})
	}
}

func containsText(list []string, part string) bool {
	return slices.ContainsFunc(list, func(s string) bool { return strings.Contains(s, part) })
}

func TestTestRunOfADraft(t *testing.T) {
	svc, d, boxes, _ := withTests(t, 0, nil)
	d.repo.EXPECT().Get(mock.Anything, domain.UserID("u-1"), domain.WorkflowID("wf-1")).Return(stored, nil)

	draft := workflows.Definition{
		Nodes:       []domain.NodeSpec{{ID: "start", Type: triggers.ManualType}, {ID: "log", Type: "output.log"}},
		Connections: []domain.Connection{{From: "start", FromPort: "main", To: "log", ToPort: "main"}},
	}

	d.executor.EXPECT().Execute(mock.Anything, mock.MatchedBy(func(w domain.Workflow) bool {
		return w.ID == "wf-1" && w.Name == "Spread watch" && w.Nodes[0].ID == "start" && w.Version == stored.Version
	}), domain.NodeID("start"), mock.Anything, mock.Anything).
		Return(engine.Result{Execution: domain.Execution{ID: "ex-1", Test: &domain.TestRun{Draft: true}}}, nil)

	_, err := svc.TestRun(context.Background(), alice, "wf-1", workflows.Test{Definition: &draft})
	require.NoError(t, err)

	require.Len(t, boxes.made, 1)
	assert.True(t, boxes.made[0].draft, "the draft ran, and nothing was saved")
}

func TestTestRunsAnHour(t *testing.T) {
	svc, d, _, _ := withTests(t, 2, nil)
	d.repo.EXPECT().Get(mock.Anything, mock.Anything, mock.Anything).Return(stored, nil)
	d.executor.EXPECT().Execute(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Return(engine.Result{Execution: domain.Execution{ID: "ex-1"}}, nil).Times(2)

	for range 2 {
		_, err := svc.TestRun(context.Background(), alice, "wf-1", workflows.Test{})
		require.NoError(t, err)
	}

	_, err := svc.TestRun(context.Background(), alice, "wf-1", workflows.Test{})
	require.ErrorIs(t, err, domain.ErrRateLimited)
	assert.Contains(t, err.Error(), "at most 2 test runs an hour")
}

func TestTestRunHidesPersonalValues(t *testing.T) {
	const secret = "https://secret.example/hook?a=1&b=2"

	hooked := flowOf(
		domain.NodeSpec{ID: "manual", Type: triggers.ManualType},
		domain.NodeSpec{ID: "hook", Type: "output.webhook", Params: map[string]any{"url": secret, "message": "{{ params.url }}"}},
	)

	// What the run did: its webhook's message, an expression, carried the address, as
	// JSON writes it.
	ran := domain.Execution{
		ID: "ex-1", Error: "failed at " + secret,
		Runs: []domain.NodeRun{{NodeID: "hook", Samples: map[string][]domain.ItemSample{
			"main": {{JSON: json.RawMessage(`{"url":"https://secret.example/hook?a=1\u0026b=2"}`)}},
		}}},
		Test: &domain.TestRun{
			Sent: []domain.Sent{
				{NodeID: "hook", Kind: domain.SentWebhook, To: secret, Personal: true, Payload: json.RawMessage(`{"content":"https://secret.example/hook?a=1\u0026b=2"}`)},
				{NodeID: "post", Kind: domain.SentHTTP, To: "https://api.example/x?to=" + neturl.QueryEscape(secret)},
			},
			Notes:    []domain.TestNote{{NodeID: "hook", Text: "posted to " + secret}},
			Personal: []string{secret},
		},
	}

	for _, tt := range []struct {
		name   string
		caller auth.Principal
		hidden bool
	}{
		{name: "an agent that may not see personal settings", caller: buildOnly, hidden: true},
		{name: "the user", caller: alice},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc, d, boxes, _ := withTests(t, 0, nil)
			d.repo.EXPECT().Get(mock.Anything, mock.Anything, mock.Anything).Return(hooked, nil)
			d.executor.EXPECT().Execute(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
				Return(engine.Result{Execution: ran}, nil)

			exec, err := svc.TestRun(context.Background(), tt.caller, "wf-1", workflows.Test{})
			require.NoError(t, err)

			require.Len(t, boxes.made, 1)
			assert.Equal(t, []string{secret}, boxes.made[0].personal, "the record keeps what to hide")

			raw, err := json.Marshal(exec)
			require.NoError(t, err)

			if tt.hidden {
				assert.NotContains(t, string(raw), "secret.example", "nowhere: where, what, notes, items or errors")
				assert.JSONEq(t, `{"content":"(hidden: a personal setting)"}`, string(exec.Test.Sent[0].Payload))
			} else {
				assert.Equal(t, secret, exec.Test.Sent[0].To)
			}

			assert.Equal(t, secret, ran.Test.Sent[0].To, "the record is not changed")
		})
	}
}

func TestTestTrades(t *testing.T) {
	trades := recent{alex: {{
		Wallet: alex, TxHash: "0xa", TokenID: "t1", Side: domain.SideSell, Dollars: decimal.RequireFromString("1"), At: now,
	}}}

	svc, d, _, _ := withTests(t, 0, trades)

	wallet := flowOf(domain.NodeSpec{ID: "wallet", Type: triggers.WalletActivityType, Params: map[string]any{
		"traders": []any{map[string]any{"label": "Alex", "address": string(alex)}}, "sides": []any{"buy"},
	}})
	d.repo.EXPECT().Get(mock.Anything, mock.Anything, mock.Anything).Return(wallet, nil)

	got, err := svc.TestTrades(context.Background(), alice, "wf-1", nil, "", "")
	require.NoError(t, err)

	require.Len(t, got, 1)
	assert.Equal(t, "Alex", got[0].Label)
	assert.Contains(t, got[0].Skip, "sell")
	assert.Equal(t, "0xa", got[0].Item["txHash"])
}

func TestTestRunsListedApart(t *testing.T) {
	svc, d, _, _ := withTests(t, 0, nil)
	d.repo.EXPECT().Get(mock.Anything, mock.Anything, mock.Anything).Return(stored, nil)
	d.executions.EXPECT().ListTests(mock.Anything, domain.WorkflowID("wf-1"), ports.PageFilter{Limit: 5}).
		Return(ports.Page[domain.Execution]{Items: []domain.Execution{{ID: "ex-1", Test: &domain.TestRun{}}}}, nil)

	page, err := svc.TestRuns(context.Background(), alice, "wf-1", ports.PageFilter{Limit: 5})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
}
