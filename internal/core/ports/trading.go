package ports

import (
	"context"
	"time"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// OrderPlacer places a workflow's orders in its mode.
type OrderPlacer interface {
	// Place tries an order and records it in the ledger: filled, partly filled, unfilled
	// or refused, with why. The error is for an order that could not be tried at all.
	Place(ctx context.Context, req domain.OrderRequest) (domain.PlacedOrder, error)
}

// BatchPlacer places a workflow's orders together (D244): live, those that pass their
// checks reach Polymarket in requests of up to 15. How each went, in their order.
type BatchPlacer interface {
	PlaceBatch(ctx context.Context, reqs []domain.OrderRequest) ([]PlaceResult, error)
}

// PlaceResult is how one order of a batch went: what OrderPlacer.Place gives for it.
type PlaceResult struct {
	Order domain.PlacedOrder
	Err   error
}

// TradingRulesReader says what a market's orders must keep to and what its fills cost.
type TradingRulesReader interface {
	TradingRules(ctx context.Context, market domain.MarketID) (domain.TradingRules, error)
}

// Ledger keeps the orders workflows placed, their paper accounts and their holdings.
type Ledger interface {
	// PaperAccount is ErrNotFound until the workflow's first paper order.
	PaperAccount(ctx context.Context, workflow domain.WorkflowID) (domain.PaperAccount, error)
	// OpenPaperAccount opens a, unless the workflow has one already: the account it has.
	OpenPaperAccount(ctx context.Context, a domain.PaperAccount) (domain.PaperAccount, error)

	// Holding is ErrNotFound for a position never held.
	Holding(ctx context.Context, key domain.HoldingKey) (domain.Holding, error)
	Holdings(ctx context.Context, workflow domain.WorkflowID) ([]domain.Holding, error)

	// OpenHoldings are the positions in a mode with shares in them, every workflow's.
	OpenHoldings(ctx context.Context, mode domain.TradingMode) ([]domain.Holding, error)
	// TraderTotals are a workflow's filled orders in a mode since then, by trader;
	// settlements are not orders.
	TraderTotals(ctx context.Context, workflow domain.WorkflowID, mode domain.TradingMode, since time.Time) ([]domain.TraderTotal, error)
	// OwnerPaperAccounts are the paper accounts of an owner's workflows; OwnerHoldings
	// their holdings, open and closed, in both modes; OwnerTraderTotals their filled orders
	// by workflow, mode and trader, on paper since each account's reset (D429).
	// Each says when the first of them filled.
	OwnerPaperAccounts(ctx context.Context, owner domain.UserID) ([]domain.PaperAccount, error)
	OwnerHoldings(ctx context.Context, owner domain.UserID) ([]domain.Holding, error)
	OwnerTraderTotals(ctx context.Context, owner domain.UserID) ([]domain.TraderTotal, error)
	// TradingOwners are the users who have traded, on paper or live (D430).
	TradingOwners(ctx context.Context) ([]domain.UserID, error)
	// ResetPaperAccount starts a's workflow's account over as a has it, its paper
	// holdings emptied; its orders stay (D107).
	ResetPaperAccount(ctx context.Context, a domain.PaperAccount) error

	// Spent is what a workflow's buys in a mode spent since then, fees included, by when
	// their fills happened (R6).
	Spent(ctx context.Context, workflow domain.WorkflowID, mode domain.TradingMode, since time.Time) (decimal.Decimal, error)
	// OwnerSpent is what a user's buys in a mode spent since then, fees included, by when
	// their fills happened (R6), all their workflows', deleted ones' too: for the admin's
	// day cap (D223).
	OwnerSpent(ctx context.Context, owner domain.UserID, mode domain.TradingMode, since time.Time) (decimal.Decimal, error)
	// OwnerUnsettled are a user's orders in a mode resting or pending: what may still
	// spend.
	OwnerUnsettled(ctx context.Context, owner domain.UserID, mode domain.TradingMode) ([]domain.PlacedOrder, error)
	// OwnerExposure is what a user has in a mode, all their workflows', a deleted one's
	// live ones too, each with its workflow's name: their holdings with shares in them, and
	// their buys resting on the book or pending. In one market only when market is set.
	// The buys are read before the holdings, so a buy that fills between the two counts
	// in both rather than in neither.
	OwnerExposure(ctx context.Context, owner domain.UserID, mode domain.TradingMode, market domain.MarketID) (Exposure, error)
	// OwnerOrders are a user's orders in a mode, all their workflows', deleted ones' too,
	// the newest first, as the filter narrows them: the order log (D228).
	OwnerOrders(ctx context.Context, owner domain.UserID, f OrderLogFilter) (Page[LoggedOrder], error)
	// OwnerActors are the agents and tokens behind a user's orders in a mode, each once,
	// by its latest name: what the log filters by (D408).
	OwnerActors(ctx context.Context, owner domain.UserID, mode domain.TradingMode) ([]domain.Actor, error)

	// Record adds an order with its fills and, with a change, what it did: in one
	// transaction, so the books always add up.
	Record(ctx context.Context, o domain.PlacedOrder, change *LedgerChange) error
	// Orders lists a workflow's orders, the newest first.
	Orders(ctx context.Context, workflow domain.WorkflowID, f PageFilter) (Page[domain.PlacedOrder], error)

	// OrdersOf are the orders of a holding, the oldest first: what it is made of.
	OrdersOf(ctx context.Context, key domain.HoldingKey) ([]domain.PlacedOrder, error)
	// Following are the live orders since then still pending, or with fills whose
	// trades are not final: what the follower looks at (D193, D204).
	Following(ctx context.Context, since time.Time) ([]domain.PlacedOrder, error)
	// Update replaces a recorded order's status, reason and fills and, with a change,
	// does it, as Record does, in one transaction.
	Update(ctx context.Context, o domain.PlacedOrder, change *LedgerChange) error
	// Order is one order by its ID; domain.ErrNotFound if there is none.
	Order(ctx context.Context, id domain.OrderID) (domain.PlacedOrder, error)
	// OpenOrders are the orders resting on the book in a mode, every workflow's, the oldest
	// first (3p3).
	OpenOrders(ctx context.Context, mode domain.TradingMode) ([]domain.PlacedOrder, error)
	// WorkflowOpenOrders are a workflow's orders resting on the book in a mode.
	WorkflowOpenOrders(ctx context.Context, workflow domain.WorkflowID, mode domain.TradingMode) ([]domain.PlacedOrder, error)

	// Claiming are a workflow's orders with claims still pending, or every workflow's for
	// an empty one, the oldest first. Record keeps an order's claims as it has them;
	// Update leaves them, and SetClaims replaces them.
	Claiming(ctx context.Context, workflow domain.WorkflowID) ([]domain.PlacedOrder, error)
	SetClaims(ctx context.Context, id domain.OrderID, claims []domain.Claim) error
}

// Exposure is what a user has in a mode's markets: what Ledger.OwnerExposure gives.
type Exposure struct {
	Holdings []NamedHolding
	Buys     []LoggedOrder
}

// NamedHolding is a holding with its workflow's name, or the one it had when it was
// deleted.
type NamedHolding struct {
	domain.Holding

	Workflow string
	Deleted  bool
}

// Exposures read what a user has in markets across all their workflows, for the code
// SDK: what they hold, and their cap on one market.
type Exposures interface {
	// Mode is how a workflow trades now.
	Mode(ctx context.Context, workflow domain.WorkflowID) (domain.TradingMode, error)
	// HoldingsAcross are what all the owner's workflows hold in mode, by market and
	// outcome, with their buys resting or on their way: in one market when market is set.
	HoldingsAcross(ctx context.Context, owner domain.UserID, mode domain.TradingMode, market domain.MarketID) ([]MarketHolding, error)
	// MarketRoom is the owner's cap on a market in mode, and what is left under it.
	MarketRoom(ctx context.Context, owner domain.UserID, mode domain.TradingMode, market domain.MarketID) (MarketRoom, error)
}

// MarketHolding is what a user's workflows hold of one outcome in a mode, at cost, and
// what their buys resting on the book or on their way in it may still get and spend.
type MarketHolding struct {
	Market        domain.MarketID
	Token         domain.TokenID
	Shares        decimal.Decimal
	Cost          decimal.Decimal // fees included
	RestingShares decimal.Decimal
	Resting       decimal.Decimal
	Workflows     []MarketHolder // those that hold it or bid for it
}

// MarketHolder is one workflow's part of a MarketHolding.
type MarketHolder struct {
	WorkflowID    domain.WorkflowID
	Name          string
	Deleted       bool // its live holding outlived it
	Shares        decimal.Decimal
	Cost          decimal.Decimal
	RestingShares decimal.Decimal
	Resting       decimal.Decimal
}

// MarketRoom is a user's cap on one market in a mode, and what counts against it now.
type MarketRoom struct {
	Mode   domain.TradingMode
	Market domain.MarketID
	// Cap is the most all the user's workflows may put in the market; HasCap false, none.
	Cap    decimal.Decimal
	HasCap bool
	// Held is what they hold there, at cost; Resting, what their buys resting on the book
	// or on their way may still spend; Used, the two together.
	Held, Resting, Used decimal.Decimal
	// Left is what a buy may add: the cap less Used, never below zero; zero with no cap.
	Left decimal.Decimal
}

// LedgerChange is what a filled order does to the books.
type LedgerChange struct {
	Cash    decimal.Decimal // added to the paper account; a buy's is negative
	Holding domain.Holding  // as the order leaves it
}

// OrderLogFilter narrows a user's orders in a mode: to a wallet, a workflow or a status,
// when set.
type OrderLogFilter struct {
	PageFilter

	Mode       domain.TradingMode
	WalletID   domain.WalletID
	WorkflowID domain.WorkflowID
	Status     domain.OrderStatus
	// By is who is behind them (D408): ByYou, or an agent's grant or a token as ByGrant and
	// ByToken name them; empty for everyone.
	By string
}

// What OrderLogFilter.By takes: the user, an agent by its grant, a token.
const (
	ByYou   = "you"
	ByGrant = "agent:"
	ByToken = "token:"
)

// LoggedOrder is an order in the log, with its workflow's name, or the one it had when
// it was deleted (D199).
type LoggedOrder struct {
	domain.PlacedOrder

	Workflow string
	Deleted  bool
}

// PnLMarks keeps each workflow's profit and loss now and then, for today's to count from.
type PnLMarks interface {
	// Record takes samples, keeping the first of each quarter of an hour.
	Record(ctx context.Context, samples []domain.PnLSample) error
	// Between gives those kept of an owner's workflows taken from from to to, oldest first
	// for each workflow.
	Between(ctx context.Context, owner domain.UserID, from, to time.Time) ([]domain.PnLSample, error)
	// DeleteBefore deletes those of the quarters that started before then, every owner's.
	DeleteBefore(ctx context.Context, before time.Time) error
}

// PnLExtremes keeps each workflow's highest and lowest profit and loss in a mode (D430).
type PnLExtremes interface {
	// Record takes samples: each the new highest or lowest of its workflow and mode, or
	// starting them over where it counts from a later Since.
	Record(ctx context.Context, samples []domain.PnLSample) error
	// Owner gives those kept for an owner's workflows.
	Owner(ctx context.Context, owner domain.UserID) ([]domain.PnLExtremes, error)
}
