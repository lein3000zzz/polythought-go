package workflows

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/shape"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
)

// Test runs: a workflow run from one of its triggers with an item its caller gives, which
// changes nothing real. Its orders go to a paper account made for it, what it would send
// is kept instead, what its nodes remember is its own, it never waits, and nobody is told
// of it. Its record is kept apart from real runs', a short while.

const (
	// maxTestItems is the most items a test run starts with.
	maxTestItems = 100
	// tradesPerTrader is how many of each followed trader's latest trades a test run
	// offers to replay, and maxTestTrades how many in all.
	tradesPerTrader = 20
	maxTestTrades   = 100
	// tradersRead is the most followed traders whose trades one look reads, each a call to
	// Polymarket's Data API, which real triggers share: the first rows of the table.
	tradersRead = 20
)

// TestRuns are what test runs need.
type TestRuns struct {
	// Sandbox makes the sandbox one goes in: a paper account of its own, what it would
	// send kept, its nodes' memory its own, its questions answered as given.
	Sandbox func(r SandboxRun) ports.Sandbox
	// Types are each owner's node types, for what a trigger emits.
	Types engine.Catalog
	// Trades are a trader's latest trades, for replaying one as Wallet activity would
	// have; optional: without it, a Wallet activity trigger needs its item given.
	Trades TraderTrades
	// PerHour is the most test runs a user may start in an hour, read on each; 0 for no
	// limit.
	PerHour func() int
}

// SandboxRun is what a test run's sandbox is for.
type SandboxRun struct {
	Workflow domain.Workflow
	Draft    bool // the graph is not the one saved
	Answers  map[domain.NodeID]json.RawMessage
	// Personal are the values of its personal settings, for its record to hide them from
	// those who may not see them, wherever they turn up.
	Personal []string
}

// TraderTrades reads a trader's latest trades, the newest first.
type TraderTrades interface {
	Recent(ctx context.Context, wallet domain.WalletAddress, limit int) ([]domain.TraderTrade, error)
}

// WithTestRuns lets users test their workflows.
func WithTestRuns(t TestRuns) Option {
	return func(s *Service) {
		s.tests = &t
		s.testCap = &testCap{now: func() time.Time { return s.now() }, runs: map[domain.UserID]*lastHour{}}
	}
}

// Test is a test run asked for: of what, from which trigger, with what.
type Test struct {
	// Definition is the graph to run, not saved: the editor's draft, or one an agent gives
	// as update_workflow takes one. Nil runs the workflow as saved.
	Definition *Definition
	// Trigger is the trigger it starts from; empty for the workflow's only one.
	Trigger domain.NodeID
	// Port is the trigger's output the item goes out of; empty for its first.
	Port string
	// Item is what the trigger would have emitted: one item's fields, or a list of items,
	// as JSON, held to the fields it emits. Manual and Schedule need none.
	Item json.RawMessage
	// Call is what an Inbound webhook trigger is called with.
	Call Call
	// Trade picks a followed trader's recent trade for a Wallet activity trigger, which
	// without an item replays the latest it would have started on.
	Trade *TradePick
	// Answers are what to answer the nodes that ask, by node: a question with a button's
	// text or its index from 0; a task for the owner's agents with what they would answer.
	Answers map[domain.NodeID]json.RawMessage
}

// TradePick picks one of the recent trades TestTrades lists.
type TradePick struct {
	// Trader is whose: an address the trigger follows; empty for any.
	Trader domain.WalletAddress
	// Key is which, as TestTrades gives it; empty for the latest the trigger would have
	// started on.
	Key string
}

// TestTrade is a followed trader's recent trade, as Wallet activity would have started
// the workflow on it.
type TestTrade struct {
	// Key picks it for a test run.
	Key   string
	Trade domain.TraderTrade
	// Label is the trader's, as the trigger's row has it.
	Label string
	// Item is the item the trigger would have started the workflow with.
	Item map[string]any
	// Skip says why the trigger would have skipped it, if it would: a side it does not
	// follow, say. A test run replays it all the same.
	Skip string
}

// hiddenTo stands for where a test run would have sent something, when that is a personal
// setting the caller may not see.
const hiddenTo = "(hidden: a personal setting)"

// testCap counts the test runs each user started in the last hour.
type testCap struct {
	now func() time.Time

	mu   sync.Mutex
	runs map[domain.UserID]*lastHour
}

// allow says whether a user may start another test run, counting it if so.
func (c *testCap) allow(user domain.UserID, most int) bool {
	if most <= 0 {
		return true
	}

	minute := c.now().Unix() / 60

	c.mu.Lock()
	defer c.mu.Unlock()

	h := c.runs[user]
	if h == nil {
		h = &lastHour{}
		c.runs[user] = h
	}

	total := 0

	for i := range h.minute {
		if minute-h.minute[i] < 60 {
			total += h.runs[i]
		}
	}

	if total >= most {
		return false
	}

	slot := minute % 60
	if h.minute[slot] != minute {
		h.minute[slot], h.runs[slot] = minute, 0
	}

	h.runs[slot]++

	return true
}

// TestRun runs one of the user's workflows as a test: as saved, or as t.Definition has it,
// from one of its triggers with the item t gives, in a sandbox, so that nothing real
// changes. A workflow that trades live is tested on paper too: no confirmation is asked,
// no wallet touched. It waits for the end, and returns the run, what it did instead of
// acting under its Test.
func (s *Service) TestRun(ctx context.Context, p auth.Principal, id domain.WorkflowID, t Test) (domain.Execution, error) {
	if s.tests == nil {
		return domain.Execution{}, fmt.Errorf("%w: test runs are not available here", domain.ErrForbidden)
	}

	w, draft, err := s.testable(ctx, p, id, t.Definition)
	if err != nil {
		return domain.Execution{}, err
	}

	reg, err := s.tests.Types.For(ctx, w.OwnerID)
	if err != nil {
		return domain.Execution{}, err
	}

	trigger, err := testTrigger(reg, w, t.Trigger)
	if err != nil {
		return domain.Execution{}, err
	}

	for node := range t.Answers {
		if _, ok := w.Node(node); !ok {
			return domain.Execution{}, fmt.Errorf("%w: an answer for node %q, which the workflow does not have", domain.ErrInvalidInput, node)
		}
	}

	output, notes, err := s.testOutput(ctx, reg, w, trigger, t)
	if err != nil {
		return domain.Execution{}, err
	}

	// Counted once it holds together, so a mistake in what was given costs nothing.
	if most := s.tests.PerHour(); !s.testCap.allow(p.User.ID, most) {
		return domain.Execution{}, fmt.Errorf("%w: at most %d test runs an hour; try again later", domain.ErrRateLimited, most)
	}

	sb := s.tests.Sandbox(SandboxRun{Workflow: w, Draft: draft, Answers: t.Answers, Personal: s.personalValues(w)})
	for _, n := range notes {
		sb.Note(trigger, n)
	}

	res, err := s.executor.Execute(ctx, w, trigger, output,
		engine.KeepSamples(), engine.By(p.Actor(domain.ActorRan)), engine.InSandbox(sb))
	if err != nil {
		return domain.Execution{}, err
	}

	s.log.Info(ctx, "Workflow test run", "user_id", p.User.ID, "workflow_id", w.ID, "execution_id", res.Execution.ID,
		"status", res.Execution.Status, "draft", draft)

	return s.testForCaller(p, res.Execution), nil
}

// testable is the workflow a test run runs, as saved or as def has it, checked as running
// or saving it is, and whether it is a draft. Its credentials need the user's leave for
// a token or an agent; its orders need no scope, as they trade nothing real.
func (s *Service) testable(ctx context.Context, p auth.Principal, id domain.WorkflowID, def *Definition) (domain.Workflow, bool, error) {
	w, err := s.repo.Get(ctx, p.User.ID, id)
	if err != nil {
		return domain.Workflow{}, false, err
	}

	draft := def != nil

	if draft {
		d := *def
		if strings.TrimSpace(d.Name) == "" {
			d.Name = w.Name
		}

		if w, err = s.applied(ctx, w, s.keepHidden(d, w.Nodes)); err != nil {
			return domain.Workflow{}, false, err
		}
	} else if err := s.validator.Validate(ctx, w); err != nil {
		return domain.Workflow{}, false, err
	}

	return w, draft, s.credentialsAllowed(p, w)
}

// testTrigger is the trigger a test run starts from: the one named, or the only one.
func testTrigger(reg *engine.Registry, w domain.Workflow, named domain.NodeID) (domain.NodeID, error) {
	isTrigger := func(n domain.NodeSpec) bool {
		_, trigger, ok := reg.Type(n.Type)
		return ok && trigger
	}

	if named != "" {
		n, ok := w.Node(named)
		if !ok {
			return "", fmt.Errorf("%w: the workflow has no node %q", domain.ErrInvalidInput, named)
		}

		if !isTrigger(n) {
			return "", fmt.Errorf("%w: %q is not a trigger, and a test run starts from one", domain.ErrInvalidInput, named)
		}

		return named, nil
	}

	var found []domain.NodeID

	for _, n := range w.Nodes {
		if isTrigger(n) {
			found = append(found, n.ID)
		}
	}

	switch len(found) {
	case 0:
		return "", fmt.Errorf("%w: the workflow has no trigger", domain.ErrInvalidInput)
	case 1:
		return found[0], nil
	}

	return "", fmt.Errorf("%w: the workflow has several triggers, %s: name the one to start from",
		domain.ErrInvalidInput, strings.Join(quoted(found), ", "))
}

func quoted(ids []domain.NodeID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = fmt.Sprintf("%q", id)
	}

	return out
}

// testOutput is what the trigger emits to start the test run, as t gives it, and what the
// run should note of it.
func (s *Service) testOutput(ctx context.Context, reg *engine.Registry, w domain.Workflow, trigger domain.NodeID, t Test) (engine.Ports, []string, error) {
	spec, _ := w.Node(trigger)
	typ, _, _ := reg.Type(spec.Type)

	call := t.Call.normal()

	switch {
	case call.given() && spec.Type != triggers.WebhookType:
		return nil, nil, fmt.Errorf("%w: %q is not an inbound webhook trigger, and only those take a body and a query",
			domain.ErrInvalidInput, trigger)
	case t.Trade != nil && spec.Type != triggers.WalletActivityType:
		return nil, nil, fmt.Errorf("%w: %q is not a Wallet activity trigger, and only those replay a trader's trade",
			domain.ErrInvalidInput, trigger)
	case len(bytes.TrimSpace(t.Item)) > 0 && (call.given() || t.Trade != nil):
		return nil, nil, fmt.Errorf("%w: give the item, or what makes it, not both", domain.ErrInvalidInput)
	}

	if len(bytes.TrimSpace(t.Item)) > 0 {
		out, err := givenItems(typ, spec, t.Port, t.Item)
		return out, nil, err
	}

	switch spec.Type {
	case triggers.ManualType:
		return triggers.ManualOutput(), nil, nil
	case triggers.ScheduleType:
		return triggers.ScheduleOutput(s.now()), nil, nil
	case triggers.WebhookType:
		if len(call.Body) > 0 && !json.Valid(call.Body) {
			return nil, nil, fmt.Errorf("%w: the body is not JSON", domain.ErrInvalidInput)
		}

		c, err := triggers.WebhookCall(call.Body, call.Query, s.now())
		if err != nil {
			return nil, nil, err
		}

		return triggers.WebhookOutput(c), nil, nil
	case triggers.WalletActivityType:
		return s.pickedTrade(ctx, reg, w, trigger, t.Trade)
	}

	return nil, nil, fmt.Errorf("%w: %q starts on what happens elsewhere: give the item it would start with, with %s",
		domain.ErrInvalidInput, trigger, fieldsOf(typ))
}

// givenItems are the items given for a trigger to emit: one object or a list of them, out
// of its port, each held to the fields it emits.
func givenItems(typ engine.NodeType, spec domain.NodeSpec, port string, raw json.RawMessage) (engine.Ports, error) {
	if port == "" {
		port = engine.DefaultPort
	}

	if outs := typ.OutputsOf(spec.Params); !slices.Contains(outs, port) {
		return nil, fmt.Errorf("%w: the trigger has no output %q, only %s", domain.ErrInvalidInput, port, strings.Join(outs, ", "))
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // exact: a price stays 0.53

	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("%w: the item is not JSON: %w", domain.ErrInvalidInput, err)
	}

	var list []any

	switch x := v.(type) {
	case map[string]any:
		list = []any{x}
	case []any:
		list = x
	default:
		return nil, fmt.Errorf("%w: the item is an object of its fields, or a list of them", domain.ErrInvalidInput)
	}

	if len(list) == 0 || len(list) > maxTestItems {
		return nil, fmt.Errorf("%w: give 1 to %d items", domain.ErrInvalidInput, maxTestItems)
	}

	var fields []engine.Field
	if typ.Items != nil && !typ.Items.Received() {
		fields = typ.Items.Fields
	}

	items := make([]engine.Item, len(list))

	for i, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: item %d is not an object of its fields", domain.ErrInvalidInput, i+1)
		}

		exact(fields, m)

		if err := shape.Has(fields, m); err != nil {
			return nil, fmt.Errorf("%w: item %d is not what %s emits: %w", domain.ErrInvalidInput, i+1, typ.Label, err)
		}

		items[i] = engine.Item{JSON: m}
	}

	return engine.Ports{port: items}, nil
}

// exact makes a number given where a decimal goes the text of it, as items carry decimals:
// 0.53 as "0.53".
func exact(fields []engine.Field, item map[string]any) {
	for _, f := range fields {
		switch v := item[f.Name].(type) {
		case json.Number:
			if f.Kind == engine.FieldDecimal {
				if d, err := decimal.NewFromString(v.String()); err == nil {
					item[f.Name] = d.String()
				}
			}
		case map[string]any:
			if f.Kind == engine.FieldObject {
				exact(f.Fields, v)
			}
		case []any:
			if f.Kind == engine.FieldList && f.Of != nil && f.Of.Kind == engine.FieldObject {
				for _, e := range v {
					if m, ok := e.(map[string]any); ok {
						exact(f.Of.Fields, m)
					}
				}
			}
		}
	}
}

// fieldsOf names the fields a trigger emits, for saying what an item needs.
func fieldsOf(typ engine.NodeType) string {
	if typ.Items == nil || len(typ.Items.Fields) == 0 {
		return "the fields it emits"
	}

	names := make([]string, len(typ.Items.Fields))
	for i, f := range typ.Items.Fields {
		names[i] = f.Name
	}

	return "its fields " + strings.Join(names, ", ")
}

// pickedTrade is the item of the trade the pick names, of the followed traders' latest:
// the latest the trigger would have started on, when it names none.
func (s *Service) pickedTrade(ctx context.Context, reg *engine.Registry, w domain.Workflow, trigger domain.NodeID, pick *TradePick) (engine.Ports, []string, error) {
	if pick == nil {
		pick = &TradePick{}
	}

	trades, err := s.testTrades(ctx, reg, w, trigger, pick.Trader)
	if err != nil {
		return nil, nil, err
	}

	i := slices.IndexFunc(trades, func(t TestTrade) bool {
		if pick.Key != "" {
			return strings.EqualFold(t.Key, pick.Key)
		}

		return t.Skip == ""
	})

	if i < 0 {
		if pick.Key != "" {
			return nil, nil, fmt.Errorf("%w: no recent trade %q of the traders it follows; list them again", domain.ErrInvalidInput, pick.Key)
		}

		return nil, nil, fmt.Errorf("%w: none of the traders it follows has a recent trade it would start on; give the item instead",
			domain.ErrInvalidInput)
	}

	picked := trades[i]
	notes := []string{fmt.Sprintf("Replayed %s's %s of %s shares at %s, from %s.", picked.Label, picked.Trade.Side,
		picked.Trade.Shares, picked.Trade.Price, picked.Trade.At.UTC().Format(time.RFC3339))}

	if picked.Skip != "" {
		notes = append(notes, "Wallet activity would have skipped this trade: "+picked.Skip+". The test run replayed it all the same.")
	}

	return engine.Ports{engine.DefaultPort: {{JSON: picked.Item}}}, notes, nil
}

// TestTrades are the latest trades of the traders a Wallet activity trigger follows, the
// newest first, as it would have started the workflow on each: for picking one to replay
// in a test run. The trigger is as saved, or as def has it; with trader, only theirs.
func (s *Service) TestTrades(ctx context.Context, p auth.Principal, id domain.WorkflowID, def *Definition, trigger domain.NodeID, trader domain.WalletAddress) ([]TestTrade, error) {
	if s.tests == nil {
		return nil, fmt.Errorf("%w: test runs are not available here", domain.ErrForbidden)
	}

	w, _, err := s.testable(ctx, p, id, def)
	if err != nil {
		return nil, err
	}

	reg, err := s.tests.Types.For(ctx, w.OwnerID)
	if err != nil {
		return nil, err
	}

	if trigger, err = testTrigger(reg, w, trigger); err != nil {
		return nil, err
	}

	return s.testTrades(ctx, reg, w, trigger, trader)
}

func (s *Service) testTrades(ctx context.Context, reg *engine.Registry, w domain.Workflow, trigger domain.NodeID, trader domain.WalletAddress) ([]TestTrade, error) {
	spec, _ := w.Node(trigger)
	if spec.Type != triggers.WalletActivityType {
		return nil, fmt.Errorf("%w: %q is not a Wallet activity trigger", domain.ErrInvalidInput, trigger)
	}

	if s.tests.Trades == nil {
		return nil, fmt.Errorf("%w: traders' trades cannot be read here; give the item instead", domain.ErrInvalidInput)
	}

	typ, _, _ := reg.Type(spec.Type)

	params, err := engine.LiteralParams(typ, spec.Params).Resolve(engine.ItemRef{})
	if err != nil {
		return nil, err
	}

	followed, err := triggers.Followed(params)
	if err != nil {
		return nil, fmt.Errorf("%w: its settings: %w", domain.ErrInvalidInput, err)
	}

	if trader != "" {
		followed = slices.DeleteFunc(followed, func(a domain.WalletAddress) bool { return !strings.EqualFold(string(a), string(trader)) })
		if len(followed) == 0 {
			return nil, fmt.Errorf("%w: the trigger follows no trader at %s, or their row is off", domain.ErrInvalidInput, trader)
		}
	}

	if len(followed) > tradersRead {
		followed = followed[:tradersRead]
	}

	var out []TestTrade

	for _, wallet := range followed {
		recent, err := s.tests.Trades.Recent(ctx, wallet, tradesPerTrader)
		if err != nil {
			return nil, fmt.Errorf("%s's trades: %w", wallet, err)
		}

		for _, tr := range recent {
			item, skip, err := triggers.WalletItem(params, tr)
			if err != nil {
				continue
			}

			label, _ := item["trader"].(map[string]any)["label"].(string)
			out = append(out, TestTrade{Key: triggers.TradeKey(tr), Trade: tr, Label: label, Item: item, Skip: skip})
		}
	}

	slices.SortStableFunc(out, func(a, b TestTrade) int { return b.Trade.At.Compare(a.Trade.At) })

	if len(out) > maxTestTrades {
		out = out[:maxTestTrades]
	}

	return out, nil
}

// TestRuns lists the workflow's test runs, the newest first.
func (s *Service) TestRuns(ctx context.Context, p auth.Principal, id domain.WorkflowID, f ports.PageFilter) (ports.Page[domain.Execution], error) {
	if _, err := s.repo.Get(ctx, p.User.ID, id); err != nil {
		return ports.Page[domain.Execution]{}, err
	}

	page, err := s.executions.ListTests(ctx, id, f)
	for i, e := range page.Items {
		page.Items[i] = s.testForCaller(p, e)
	}

	return page, err
}

// minPersonal is the shortest personal value hidden wherever it turns up: a shorter one
// would hide too much else.
const minPersonal = 8

// personalValues are the values of w's personal settings, such as a webhook's address,
// each once.
func (s *Service) personalValues(w domain.Workflow) []string {
	if s.personal == nil {
		return nil
	}

	var out []string

	for _, n := range w.Nodes {
		for _, name := range s.personal(n.Type) {
			if v, ok := n.Params[name].(string); ok && len(strings.TrimSpace(v)) >= minPersonal && !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
	}

	return out
}

// testForCaller is a test run as the caller may see it. For a token or an agent whose
// user has not let them see personal settings, the values of those it ran with are hidden
// wherever they turn up: where it would have sent something, what it would have sent, its
// notes, items and errors. An expression can put a webhook's address in its message, say.
func (s *Service) testForCaller(p auth.Principal, e domain.Execution) domain.Execution {
	if e.Test == nil || p.SeesPersonal() {
		return e
	}

	t := *e.Test
	hide := hider(t.Personal)
	t.Personal = nil

	t.Sent = slices.Clone(t.Sent)
	for i, sent := range t.Sent {
		if sent.Personal {
			sent.To = hiddenTo
		}

		sent.To, sent.Payload = hide(sent.To), hideJSON(hide, sent.Payload)
		t.Sent[i] = sent
	}

	t.Notes = slices.Clone(t.Notes)
	for i := range t.Notes {
		t.Notes[i].Text = hide(t.Notes[i].Text)
	}

	e.Test, e.Error = &t, hide(e.Error)

	e.Runs = slices.Clone(e.Runs)
	for i, r := range e.Runs {
		r.Error = hide(r.Error)

		if r.Samples != nil {
			samples := make(map[string][]domain.ItemSample, len(r.Samples))
			for port, items := range r.Samples {
				for _, it := range items {
					samples[port] = append(samples[port], domain.ItemSample{JSON: hideJSON(hide, it.JSON), Error: hide(it.Error)})
				}
			}

			r.Samples = samples
		}

		e.Runs[i] = r
	}

	return e
}

// hideJSON is raw with what hide hides hidden; nothing stays nothing.
func hideJSON(hide func(string) string, raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}

	return json.RawMessage(hide(string(raw)))
}

// hider replaces each of values in a text, as it is, as JSON writes it inside a string,
// and as a URL's query writes it.
func hider(values []string) func(string) string {
	var pairs []string

	for _, v := range values {
		quoted, _ := json.Marshal(v)
		pairs = append(pairs, v, hiddenTo, string(quoted[1:len(quoted)-1]), hiddenTo, url.QueryEscape(v), hiddenTo)
	}

	if len(pairs) == 0 {
		return func(s string) string { return s }
	}

	r := strings.NewReplacer(pairs...)

	return r.Replace
}

// PruneTestRuns deletes test runs that finished before the retention window.
func (s *Service) PruneTestRuns(ctx context.Context, retention time.Duration) (int64, error) {
	return s.executions.DeleteTestsBefore(ctx, s.now().Add(-retention))
}

// Backtestable is one of the user's workflows as saved, checked as running it is, its
// credentials the caller's to use: what a backtest replays.
func (s *Service) Backtestable(ctx context.Context, p auth.Principal, id domain.WorkflowID) (domain.Workflow, error) {
	w, _, err := s.testable(ctx, p, id, nil)

	return w, err
}

// ForCaller is a test run, or a backtest's run, as the caller may see it: for a token or
// an agent not let see personal settings, their values hidden wherever they turn up.
func (s *Service) ForCaller(p auth.Principal, e domain.Execution) domain.Execution {
	return s.testForCaller(p, e)
}
