package domain

import (
	"encoding/json"
	"time"

	"github.com/shopspring/decimal"
)

// TestRun is what a test run did where a real run would have acted: a run of a workflow,
// from one trigger with an item its caller gave, that changes nothing real. Its orders go
// to a paper account made for it and thrown away after; what it would have sent is kept
// here instead; what its nodes remember is its own. A real run has none.
type TestRun struct {
	// Draft says it ran a graph not saved: the editor's, or one an agent gave.
	Draft bool

	// Account is the paper account made for it: its orders and what they left.
	Account TestAccount

	// Sent is what it would have sent, in order: messages, calls, rows.
	Sent []Sent

	// Notes are where it went otherwise than a real run would: a wait it did not wait
	// out, say.
	Notes []TestNote

	// Personal are the values of the personal settings it ran with, such as a webhook's
	// address: hidden wherever they turn up in it from those who may not see them. Never
	// shown.
	Personal []string

	// Backtest is the backtest it is a run of; empty for a test run. A backtest's runs
	// share one paper account: Account is it as the run left it, and its orders those
	// placed or changed since the run before, the past's fills between runs included.
	Backtest BacktestID
}

// TestAccount is a test run's own paper account, as the run left it.
type TestAccount struct {
	StartedWith decimal.Decimal
	Cash        decimal.Decimal
	Orders      []PlacedOrder // the oldest first
	Holdings    []Holding
}

// What a test run would have sent.
const (
	SentTelegram  = "telegram"  // a message to the owner on Telegram
	SentQuestion  = "question"  // a question to the owner on Telegram, a button an option
	SentWebhook   = "webhook"   // a POST of JSON to an address
	SentHTTP      = "http"      // a request that could change something
	SentDataset   = "dataset"   // rows written to a dataset
	SentAgentTask = "agentTask" // a task handed to the owner's agents
)

// Sent is something a test run would have sent, kept instead.
type Sent struct {
	NodeID NodeID
	Kind   string // one of the Sent kinds
	// To is where it would have gone: an address, a dataset's name, the owner's Telegram.
	To string
	// Personal says To is a personal setting's value, such as a webhook's address, hidden
	// from those who may not see those.
	Personal bool
	// Method is an HTTP request's: POST, PUT and the like.
	Method string
	// Headers name the headers it would have sent. Their values are not kept: some come
	// from credentials.
	Headers []string
	// Payload is all it would have sent, as JSON.
	Payload json.RawMessage
	At      time.Time
}

// TestNote is something a test run did otherwise than a real run would, at a node.
type TestNote struct {
	NodeID NodeID
	Text   string
}
