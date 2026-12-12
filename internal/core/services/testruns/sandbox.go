// Package testruns runs workflows without changing anything real: a test run's orders go
// to a paper account made for it, what it would send is kept instead, what its nodes
// remember is its own. The ports nodes act through are wrapped here: in a test run they
// act on its sandbox, and otherwise as they always do.
package testruns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/ai"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
)

var _ ports.Sandbox = (*Sandbox)(nil)

// maxKept is the most a sandbox keeps of what it would have sent, as JSON: past it, what
// comes next is listed without its payload.
const maxKept = 512 << 10

// ErrUnknownSandbox refuses to act in a sandbox these ports do not know: rather than act
// for real, they do nothing.
var ErrUnknownSandbox = errors.New("a sandbox these ports cannot act in")

// Reads are what a test run reads as a real run does: the live books and markets its paper
// orders fill against, and what a paper account starts with.
type Reads struct {
	Books        ports.OrderBookReader
	Rules        ports.TradingRulesReader
	Markets      ports.MarketReader
	PaperBalance func() decimal.Decimal
	Logger       logging.Logger
	Now          func() time.Time // optional: time.Now
}

// Maker makes test runs' sandboxes.
type Maker struct {
	reads Reads
}

func NewMaker(reads Reads) *Maker {
	if reads.Now == nil {
		reads.Now = time.Now
	}

	return &Maker{reads: reads}
}

// Run is what a sandbox is for: one test run of a workflow.
type Run struct {
	Workflow domain.Workflow
	// Draft says the graph is not the one saved.
	Draft bool
	// Answers are what to answer the nodes that ask, by node: for a question, a button's
	// text or its index from 0; for a task for the owner's agents, what they would answer.
	Answers map[domain.NodeID]json.RawMessage
	// Personal are the values of the workflow's personal settings, which its record keeps
	// to hide them from those who may not see them.
	Personal []string
}

// Sandbox is one test run's: a paper account of its own, what it would have sent, what
// its nodes remember, and the answers it was given.
type Sandbox struct {
	run     Run
	now     func() time.Time
	balance decimal.Decimal

	ledger  *ledger
	trading *trading.Service
	memory  *memory
	store   *store

	// past, for a backtest's sandbox, is the backtest's: what its nodes read as of its
	// clock. Nil for a test run.
	past *backtest

	mu    sync.Mutex
	sent  []domain.Sent
	kept  int // bytes of payload kept
	notes []domain.TestNote
}

// New is a sandbox for one test run of r.Workflow, its paper account opening with what a
// paper account starts with now.
func (m *Maker) New(r Run) *Sandbox {
	l, mem := newLedger(), newMemory()
	balance := m.reads.PaperBalance()

	return &Sandbox{
		run: r, now: m.reads.Now, balance: balance, ledger: l, memory: mem, store: newStore(),
		// The trading service as it trades on paper, with nothing live: no exchange, no
		// keys, no notices, no listeners. Its books are this run's alone. With no users it
		// knows no cap on one market: the owner's cap neither checks a test run's buys nor
		// counts them, as its account is in no one's real books. Its orders' claims count
		// in the run's own memory, never the workflow's.
		trading: trading.New(trading.Deps{
			Ledger: l, Books: m.reads.Books, Rules: m.reads.Rules, Markets: m.reads.Markets, Logger: m.reads.Logger,
			PaperBalance: func() decimal.Decimal { return balance }, Now: m.reads.Now,
			LiveOn: func() bool { return false }, Claims: mem,
		}),
	}
}

// Capture keeps what the run would have sent, its payload while there is room.
func (s *Sandbox) Capture(c domain.Sent) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if c.At.IsZero() {
		c.At = s.now().UTC()
	}

	if s.kept+len(c.Payload) > maxKept {
		size := len(c.Payload)
		c.Payload, _ = json.Marshal(fmt.Sprintf("(%d KiB, past what a test run keeps)", max(size>>10, 1)))
	}

	s.kept += len(c.Payload)
	s.sent = append(s.sent, c)
}

// Note keeps something the run did otherwise than a real run would; the same note at a
// node once.
func (s *Sandbox) Note(node domain.NodeID, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	n := domain.TestNote{NodeID: node, Text: text}
	if !slices.Contains(s.notes, n) {
		s.notes = append(s.notes, n)
	}
}

// Answer is the payload to resume a node that asks with, as the run was told to answer
// it. A task for the owner's agents is kept as what it would have handed them, answered
// or not.
func (s *Sandbox) Answer(node domain.NodeID, q *ports.WaitQuestion, t *ports.WaitTask) (map[string]any, bool, error) {
	if t != nil {
		if raw, err := json.Marshal(t); err == nil {
			s.Capture(domain.Sent{NodeID: node, Kind: domain.SentAgentTask, To: "your agents", Payload: raw})
		}
	}

	raw, given := s.run.Answers[node]
	if !given {
		return nil, false, nil
	}

	var answer any

	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()

	if err := dec.Decode(&answer); err != nil {
		return nil, false, fmt.Errorf("%w: its answer is not JSON: %w", domain.ErrInvalidInput, err)
	}

	switch {
	case q != nil:
		i, err := option(q.Options, answer)
		if err != nil {
			return nil, false, err
		}

		s.Note(node, fmt.Sprintf("Answered %q, as the test run was told to.", q.Options[i]))

		return map[string]any{"option": i}, true, nil

	case t != nil:
		payload, err := taskAnswer(t, answer)
		if err != nil {
			return nil, false, err
		}

		s.Note(node, "Answered as the test run was told to, for your agents.")

		return payload, true, nil
	}

	return nil, false, fmt.Errorf("%w: it waits for an answer a test run cannot give", domain.ErrInvalidInput)
}

// option is the index of the button an answer names: by its text, or its index from 0.
func option(options []string, answer any) (int, error) {
	switch a := answer.(type) {
	case string:
		if i := slices.Index(options, a); i >= 0 {
			return i, nil
		}

		if i := slices.IndexFunc(options, func(o string) bool { return strings.EqualFold(o, a) }); i >= 0 {
			return i, nil
		}
	case json.Number:
		if i, err := a.Int64(); err == nil && i >= 0 && int(i) < len(options) {
			return int(i), nil
		}
	}

	return 0, fmt.Errorf("%w: %v is none of its buttons: give one's text, or its index from 0, of %q",
		domain.ErrInvalidInput, answer, options)
}

// taskAnswer is a task's answer as the waits service gives it to the node: an object of
// answer, answers or failed as it is; else, one answer for a task asked together, a list,
// an answer an item, for one asked of each.
func taskAnswer(t *ports.WaitTask, answer any) (map[string]any, error) {
	if m, ok := answer.(map[string]any); ok && len(m) == 1 {
		for _, k := range []string{ai.TaskAnswer, ai.TaskAnswers, ai.TaskFailed} {
			if _, has := m[k]; has {
				return m, nil
			}
		}
	}

	if t.Call == ai.CallTogether {
		return map[string]any{ai.TaskAnswer: answer}, nil
	}

	list, ok := answer.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: it asks of each item: answer with a list, an answer an item", domain.ErrInvalidInput)
	}

	return map[string]any{ai.TaskAnswers: list}, nil
}

// Report is what the run did instead of acting: its paper account as it left it, what it
// would have sent and its notes.
func (s *Sandbox) Report(ctx context.Context) *domain.TestRun {
	if s.past != nil {
		return s.backtestReport(ctx)
	}

	acc := domain.TestAccount{StartedWith: s.balance, Cash: s.balance}

	if a, err := s.ledger.PaperAccount(ctx, s.run.Workflow.ID); err == nil {
		acc.StartedWith, acc.Cash = a.StartedWith, a.Cash
	}

	acc.Orders = s.ledger.ordersWhere(func(domain.PlacedOrder) bool { return true })
	acc.Holdings = s.ledger.holdingsWhere(func(domain.Holding) bool { return true })

	for _, o := range acc.Orders {
		if o.Status == domain.OrderOpen {
			s.Note(o.NodeID, "An order of it was left resting on the book. The test run's account is thrown away after "+
				"it, so it never fills further.")
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return &domain.TestRun{
		Draft: s.run.Draft, Account: acc, Sent: slices.Clone(s.sent), Notes: slices.Clone(s.notes),
		Personal: slices.Clone(s.run.Personal),
	}
}

// in is the sandbox a run under ctx goes in: nil for a real run, an error for one these
// ports do not know, which they must not act in.
func in(ctx context.Context) (*Sandbox, error) {
	sb := ports.SandboxOf(ctx)
	if sb == nil {
		return nil, nil
	}

	s, ok := sb.(*Sandbox)
	if !ok {
		return nil, ErrUnknownSandbox
	}

	return s, nil
}

// payload is v as JSON, for what a run would have sent.
func payload(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		raw, _ = json.Marshal(fmt.Sprintf("(could not be kept: %v)", err))
	}

	return raw
}
