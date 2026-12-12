package httpapi

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
	"github.com/lein3000zzz/polythought-go/internal/core/services/trading"
)

// TradingService shows a workflow's books to its owner: its paper account, its orders
// and its holdings (D91), and how it trades: on paper, or live from a wallet (D191).
type TradingService interface {
	PaperAccount(ctx context.Context, p auth.Principal, id domain.WorkflowID) (domain.PaperAccount, bool, decimal.Decimal, error)
	Orders(ctx context.Context, p auth.Principal, id domain.WorkflowID, f ports.PageFilter) (ports.Page[domain.PlacedOrder], error)
	Holdings(ctx context.Context, p auth.Principal, id domain.WorkflowID) ([]domain.Holding, error)
	Summary(ctx context.Context, p auth.Principal, id domain.WorkflowID, mode domain.TradingMode) (trading.Summary, error)
	Reset(ctx context.Context, p auth.Principal, id domain.WorkflowID) (domain.PaperAccount, error)

	Cancel(ctx context.Context, p auth.Principal, id domain.WorkflowID, order domain.OrderID) (domain.PlacedOrder, error)

	Setup(ctx context.Context, p auth.Principal, id domain.WorkflowID) (trading.Setup, error)
	SetSetup(ctx context.Context, p auth.Principal, id domain.WorkflowID, c trading.SetupChange) (trading.Setup, error)
	WalletCash(ctx context.Context, p auth.Principal, wallet domain.WalletID) (decimal.Decimal, error)

	SetKillSwitch(ctx context.Context, p auth.Principal, on bool) (trading.KillSwitch, error)

	OrderLog(ctx context.Context, p auth.Principal, f ports.OrderLogFilter) (ports.Page[trading.LogEntry], error)
	ExportOrders(ctx context.Context, p auth.Principal, f ports.OrderLogFilter) ([]trading.LogEntry, error)
	OrderActors(ctx context.Context, p auth.Principal) ([]domain.Actor, error)
}

// Amounts are text, as items carry decimals: exact.

type paperAccountDTO struct {
	// Open is false until the workflow's first paper order; the rest is then what an
	// account would start with.
	Open        bool       `json:"open"`
	Cash        string     `json:"cash" example:"989.65"`
	StartedWith string     `json:"startedWith" example:"1000"`
	StartedAt   *time.Time `json:"startedAt,omitempty" validate:"optional" format:"date-time"`
	// ResetAt is when it was last started over: orders before it are history.
	ResetAt *time.Time `json:"resetAt,omitempty" validate:"optional" format:"date-time"`
} // @name PaperAccount

type orderFillDTO struct {
	Price   string `json:"price"`
	Shares  string `json:"shares"`
	Dollars string `json:"dollars"`
	Fee     string `json:"fee"` // in dollars, on top of a buy, out of a sell
	// Status is how far a live fill's trade has come on chain; absent on paper.
	Status string `json:"status,omitempty" validate:"optional" enums:"matched,mined,retrying,confirmed,failed"`
} // @name OrderFill

type orderDTO struct {
	ID          string `json:"id"`
	ExecutionID string `json:"executionId,omitempty" validate:"optional"`
	NodeID      string `json:"nodeId"`
	Mode        string `json:"mode" enums:"paper,live"`
	// Trader is the wallet whose trade it copies, with their label then; absent for an
	// order copied from no one.
	Trader      string `json:"trader,omitempty" validate:"optional"`
	TraderLabel string `json:"traderLabel,omitempty" validate:"optional"`
	TokenID     string `json:"tokenId"`
	MarketID    string `json:"marketId,omitempty" validate:"optional"`
	Side        string `json:"side" enums:"buy,sell"`
	Type        string `json:"type" enums:"FOK,FAK,GTC,GTD,SETTLE"` // SETTLE: a holding closed by its market's resolution
	PostOnly    bool   `json:"postOnly"`
	// Price is the limit: the most a buy pays per share, the least a sell takes.
	Price string `json:"price"`
	// Shares asked for, or for a buy of dollars, Dollars.
	Shares  string `json:"shares,omitempty" validate:"optional"`
	Dollars string `json:"dollars,omitempty" validate:"optional"`
	// Status open is an order resting on the book, filled in part or not yet, then
	// filled, canceled or expired with what it filled; pending, a live order sent whose
	// outcome is not known yet, followed; failed, one that matched but whose trades
	// failed on chain, undone.
	Status string         `json:"status" enums:"filled,partial,open,canceled,expired,unfilled,refused,pending,failed"`
	Reason string         `json:"reason,omitempty" validate:"optional"`
	Fills  []orderFillDTO `json:"fills"`
	At     time.Time      `json:"at" format:"date-time"`
	// ExpiresAt is when a GTD's rest is cancelled.
	ExpiresAt *time.Time `json:"expiresAt,omitempty" validate:"optional" format:"date-time"`
	// QueueAhead is, for a paper order that rested on the book, the shares ahead of it in
	// the queue at its price: trades at its price use them up before it fills. Kept as it
	// last stood once the order ended; absent for other orders.
	QueueAhead string `json:"queueAhead,omitempty" validate:"optional"`
	// By is the agent or token behind its run when it was placed (D408); absent for you.
	By *actorDTO `json:"by,omitempty" validate:"optional"`
	// Claims are the places its item took in a Throttle or Only new that counts items
	// once their orders fill, and whether this order counted them; absent for none.
	Claims []orderClaimDTO `json:"claims,omitempty" validate:"optional"`
} // @name Order

// orderClaimDTO is a place an order's item took in a Throttle or Only new that counts an
// item once an order placed for it fills.
type orderClaimDTO struct {
	NodeID string `json:"nodeId"`
	// Key is the value the node counts it under, such as a trader's address; empty when
	// it counts all items together.
	Key string    `json:"key"`
	At  time.Time `json:"at" format:"date-time"` // when the item passed the node
	// State pending: the order may still fill, and the item counts meanwhile. counted: it
	// filled, at least in part, so the item counts. released: it ended with nothing
	// filled, so it counted nothing.
	State string `json:"state" enums:"pending,counted,released"`
} // @name OrderClaim

type orderPage struct {
	Orders     []orderDTO `json:"orders"`
	NextCursor string     `json:"nextCursor,omitempty" validate:"optional"`
} // @name OrderPage

type holdingDTO struct {
	Mode        string `json:"mode" enums:"paper,live"`
	Trader      string `json:"trader,omitempty" validate:"optional"`
	TraderLabel string `json:"traderLabel,omitempty" validate:"optional"`
	TokenID     string `json:"tokenId"`
	MarketID    string `json:"marketId,omitempty" validate:"optional"`
	Shares      string `json:"shares"`
	// Cost is what the shares held cost, fees included; Realized is the profit or loss
	// of those sold.
	Cost      string    `json:"cost"`
	Realized  string    `json:"realized"`
	UpdatedAt time.Time `json:"updatedAt" format:"date-time"`
} // @name Holding

type holdingList struct {
	Holdings []holdingDTO `json:"holdings"`
} // @name HoldingList

// getPaperAccount returns a workflow's paper account (D89).
//
//	@Summary	Paper account
//	@ID			getPaperAccount
//	@Tags		trading
//	@Param		id	path		string	true	"Workflow ID"
//	@Success	200	{object}	paperAccountDTO
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	404	{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id}/paper-account [get]
func (s *Server) getPaperAccount(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	a, open, start, err := s.trading.PaperAccount(ctx, p, domain.WorkflowID(c.Param("id")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	if !open {
		c.JSON(http.StatusOK, paperAccountDTO{Cash: start.String(), StartedWith: start.String()})
		return
	}

	c.JSON(http.StatusOK, toPaperAccountDTO(a))
}

func toPaperAccountDTO(a domain.PaperAccount) paperAccountDTO {
	out := paperAccountDTO{Open: true, Cash: a.Cash.String(), StartedWith: a.StartedWith.String(), StartedAt: &a.StartedAt}
	if !a.ResetAt.IsZero() {
		out.ResetAt = &a.ResetAt
	}

	return out
}

// listOrders lists the orders a workflow placed, newest first, refused ones with why.
//
//	@Summary	List orders
//	@ID			listOrders
//	@Tags		trading
//	@Param		id		path		string	true	"Workflow ID"
//	@Param		limit	query		int		false	"Page size"	minimum(1)
//	@Param		cursor	query		string	false	"nextCursor of the previous page"
//	@Success	200		{object}	orderPage
//	@Failure	400		{object}	errorBody	"invalid_input"
//	@Failure	401		{object}	errorBody	"unauthenticated"
//	@Failure	404		{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id}/orders [get]
func (s *Server) listOrders(ctx context.Context, c *app.RequestContext) {
	f, err := pageFilter(c)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	p, _ := principal(c)

	page, err := s.trading.Orders(ctx, p, domain.WorkflowID(c.Param("id")), f)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	out := orderPage{Orders: make([]orderDTO, len(page.Items)), NextCursor: page.NextCursor}
	for i, o := range page.Items {
		out.Orders[i] = toOrderDTO(o)
	}

	c.JSON(http.StatusOK, out)
}

// listHoldings lists a workflow's positions, a holding per mode, trader copied and
// outcome (D92), those sold out of included.
//
//	@Summary	List holdings
//	@ID			listHoldings
//	@Tags		trading
//	@Param		id	path		string	true	"Workflow ID"
//	@Success	200	{object}	holdingList
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	404	{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id}/holdings [get]
func (s *Server) listHoldings(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	holdings, err := s.trading.Holdings(ctx, p, domain.WorkflowID(c.Param("id")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	out := holdingList{Holdings: make([]holdingDTO, len(holdings))}
	for i, h := range holdings {
		out.Holdings[i] = toHoldingDTO(h)
	}

	c.JSON(http.StatusOK, out)
}

func toHoldingDTO(h domain.Holding) holdingDTO {
	return holdingDTO{
		Mode: string(h.Mode), Trader: string(h.Trader), TraderLabel: h.TraderLabel,
		TokenID: string(h.TokenID), MarketID: string(h.MarketID),
		Shares: h.Shares.String(), Cost: h.Cost.String(), Realized: h.Realized.String(), UpdatedAt: h.UpdatedAt,
	}
}

func toOrderDTO(o domain.PlacedOrder) orderDTO {
	amount := func(d decimal.Decimal) string {
		if d.IsZero() {
			return ""
		}

		return d.String()
	}

	out := orderDTO{
		ID: string(o.ID), ExecutionID: string(o.ExecutionID), NodeID: string(o.NodeID), Mode: string(o.Mode),
		Trader: string(o.Trader), TraderLabel: o.TraderLabel, TokenID: string(o.TokenID), MarketID: string(o.MarketID),
		Side: string(o.Side), Type: string(o.Type), PostOnly: o.PostOnly, Price: o.Price.String(),
		Shares: amount(o.Shares), Dollars: amount(o.Dollars), Status: string(o.Status), Reason: o.Reason,
		Fills: make([]orderFillDTO, len(o.Fills)), At: o.CreatedAt, By: toActorDTO(o.By),
	}

	if !o.Expires.IsZero() {
		out.ExpiresAt = &o.Expires
	}

	if o.QueueAhead.Valid {
		out.QueueAhead = o.QueueAhead.Decimal.String()
	}

	for i, f := range o.Fills {
		out.Fills[i] = orderFillDTO{
			Price: f.Price.String(), Shares: f.Shares.String(), Dollars: f.Dollars.String(), Fee: f.Fee.String(),
			Status: string(f.Status),
		}
	}

	for _, c := range o.Claims {
		out.Claims = append(out.Claims, orderClaimDTO{NodeID: string(c.NodeID), Key: c.Key, At: c.At, State: string(c.State)})
	}

	return out
}

type accountSummaryDTO struct {
	paperAccountDTO

	Mode string `json:"mode" enums:"paper,live"`
	// Worth is the cash and what the holdings are worth now. Profit is, on paper, the
	// worth less what the account started with; live, what the holdings made, sold and
	// still held.
	Worth  string `json:"worth"`
	Profit string `json:"profit"`
	// Live: the wallet trading, and whether its pUSD, the cash, could be read.
	Wallet    *walletDTO `json:"wallet,omitempty" validate:"optional"`
	CashKnown bool       `json:"cashKnown"`
	// Held is what of the paper cash resting buys hold back.
	Held string `json:"held"`
} // @name AccountSummary

type traderSummaryDTO struct {
	// Trader is absent for the orders copied from no one.
	Trader     string `json:"trader,omitempty" validate:"optional"`
	Label      string `json:"label,omitempty" validate:"optional"`
	Copies     int    `json:"copies"` // orders that filled
	Volume     string `json:"volume"` // the dollars they traded
	Realized   string `json:"realized"`
	Unrealized string `json:"unrealized"`
	Wins       int    `json:"wins"`   // closed holdings that made money
	Closed     int    `json:"closed"` // holdings sold out of, or settled
} // @name TraderSummary

type holdingSummaryDTO struct {
	holdingDTO

	Question string `json:"question,omitempty" validate:"optional"`
	Outcome  string `json:"outcome,omitempty" validate:"optional"`
	// Mark is a share's price now, the book's midpoint; absent when nobody knows, and
	// Value is then the cost.
	Mark       string `json:"mark,omitempty" validate:"optional"`
	Value      string `json:"value"`
	Unrealized string `json:"unrealized"`
} // @name HoldingSummary

type tradingSummaryDTO struct {
	Account  accountSummaryDTO   `json:"account"`
	Traders  []traderSummaryDTO  `json:"traders"`
	Holdings []holdingSummaryDTO `json:"holdings"` // open ones
} // @name TradingSummary

// getTradingSummary is how a workflow's trading went in a mode: its paper account or
// its wallet, each trader it copies, and its open holdings marked to market (D104).
//
//	@Summary	Trading results
//	@ID			getTradingSummary
//	@Tags		trading
//	@Param		id		path		string	true	"Workflow ID"
//	@Param		mode	query		string	false	"paper or live; the mode it trades in now when absent"	Enums(paper, live)
//	@Success	200		{object}	tradingSummaryDTO
//	@Failure	400		{object}	errorBody	"invalid_input"
//	@Failure	401		{object}	errorBody	"unauthenticated"
//	@Failure	404		{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id}/trading [get]
func (s *Server) getTradingSummary(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	sum, err := s.trading.Summary(ctx, p, domain.WorkflowID(c.Param("id")), domain.TradingMode(c.Query("mode")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	a := sum.Account
	out := tradingSummaryDTO{
		Account: accountSummaryDTO{
			paperAccountDTO: paperAccountDTO{Open: a.Open, Cash: a.Cash.String(), StartedWith: a.StartedWith.String()},
			Mode:            string(a.Mode), Worth: a.Worth.String(), Profit: a.Profit.String(), CashKnown: a.CashKnown,
			Held: a.Held.String(),
		},
		Traders:  make([]traderSummaryDTO, len(sum.Traders)),
		Holdings: make([]holdingSummaryDTO, len(sum.Holdings)),
	}

	if a.Open && a.Mode == domain.ModePaper {
		out.Account.StartedAt = &a.StartedAt
		if !a.ResetAt.IsZero() {
			out.Account.ResetAt = &a.ResetAt
		}
	}

	if a.Wallet != nil {
		w := toWalletDTO(*a.Wallet)
		out.Account.Wallet = &w
	}

	for i, t := range sum.Traders {
		out.Traders[i] = traderSummaryDTO{
			Trader: string(t.Trader), Label: t.Label, Copies: t.Copies, Volume: t.Volume.String(),
			Realized: t.Realized.String(), Unrealized: t.Unrealized.String(), Wins: t.Wins, Closed: t.Closed,
		}
	}

	for i, h := range sum.Holdings {
		dto := holdingSummaryDTO{
			holdingDTO: toHoldingDTO(h.Holding), Question: h.Question, Outcome: h.Outcome,
			Value: h.Value.String(), Unrealized: h.Unrealized().String(),
		}

		if h.Mark != nil {
			dto.Mark = h.Mark.String()
		}

		out.Holdings[i] = dto
	}

	c.JSON(http.StatusOK, out)
}

// resetPaperAccount starts a workflow's paper account over (D107): cash back to the Paper
// balance, holdings emptied, the orders before kept, under the reset.
//
//	@Summary	Reset the paper account
//	@ID			resetPaperAccount
//	@Tags		trading
//	@Param		id		path		string	true	"Workflow ID"
//	@Param		reason	query		string	false	"Why, kept in the workflow's history (D433): a token's words, shown as such"
//	@Success	200		{object}	paperAccountDTO
//	@Failure	401		{object}	errorBody	"unauthenticated"
//	@Failure	404		{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id}/paper-account/reset [post]
func (s *Server) resetPaperAccount(ctx context.Context, c *app.RequestContext) {
	p := reasoned(c)

	a, err := s.trading.Reset(ctx, p, domain.WorkflowID(c.Param("id")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toPaperAccountDTO(a))
}

type tradingSetupDTO struct {
	Mode string `json:"mode" enums:"paper,live"`
	// Wallet is the one live orders spend; absent when none is chosen, or it is gone.
	Wallet *walletDTO `json:"wallet,omitempty" validate:"optional"`
	// HoldsLive says it holds live shares: its wallet changes once they are sold or
	// settled (D202).
	HoldsLive bool `json:"holdsLive"`
	// Resting is how many of its live orders rest on the book: switching it off asks
	// whether to cancel them; going back to paper cancels them.
	Resting int `json:"resting"`
	// LiveAvailable says whether the server places live orders now; Why, why not.
	LiveAvailable bool   `json:"liveAvailable"`
	Why           string `json:"why,omitempty" validate:"optional"`
} // @name TradingSetup

type tradingSetupRequest struct {
	Mode     string `json:"mode" enums:"paper,live"`
	WalletID string `json:"walletId,omitempty" validate:"optional"`
	// Confirm is the owner's yes to orders spending real money (D201): going live, or
	// live from another wallet, needs it.
	Confirm bool `json:"confirm"`
} // @name TradingSetupRequest

func toTradingSetupDTO(t trading.Setup) tradingSetupDTO {
	out := tradingSetupDTO{
		Mode: string(t.Mode), HoldsLive: t.HoldsLive, Resting: t.Resting, LiveAvailable: t.LiveAvailable, Why: t.Why,
	}

	if t.Wallet != nil {
		w := toWalletDTO(*t.Wallet)
		out.Wallet = &w
	}

	return out
}

// getTradingSetup is how a workflow trades: on paper, or live from one of its owner's
// wallets (D191).
//
//	@Summary	How a workflow trades
//	@ID			getTradingSetup
//	@Tags		trading
//	@Param		id	path		string	true	"Workflow ID"
//	@Success	200	{object}	tradingSetupDTO
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	404	{object}	errorBody	"not_found"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id}/trading/setup [get]
func (s *Server) getTradingSetup(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	t, err := s.trading.Setup(ctx, p, domain.WorkflowID(c.Param("id")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toTradingSetupDTO(t))
}

// setTradingSetup switches a workflow between paper and live, and picks its wallet. Live
// needs Live trading on (D192), a wallet that can trade and the owner's confirmation
// (D201); the wallet changes only while the workflow holds nothing live (D202).
//
//	@Summary	Change how a workflow trades
//	@ID			setTradingSetup
//	@Tags		trading
//	@Param		id		path		string				true	"Workflow ID"
//	@Param		body	body		tradingSetupRequest	true	"Its mode and wallet"
//	@Param		reason	query		string	false	"Why, kept in the workflow's history (D433): a token's words, shown as such"
//	@Success	200		{object}	tradingSetupDTO
//	@Failure	400		{object}	errorBody	"invalid_input, not_confirmed or wallet_cannot_trade"
//	@Failure	401		{object}	errorBody	"unauthenticated"
//	@Failure	403		{object}	errorBody	"live_trading_off"
//	@Failure	404		{object}	errorBody	"not_found: the workflow, or the wallet"
//	@Failure	409		{object}	errorBody	"holds_live: its wallet stays while it holds live shares; orders_live: or while its live orders rest or are pending; awaits_confirmation: a token's live action waits for its user to confirm it (D406)"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/workflows/{id}/trading/setup [put]
func (s *Server) setTradingSetup(ctx context.Context, c *app.RequestContext) {
	var req tradingSetupRequest

	if err := decodeJSON(c, &req); err != nil {
		s.fail(ctx, c, err)
		return
	}

	p := reasoned(c)

	t, err := s.trading.SetSetup(ctx, p, domain.WorkflowID(c.Param("id")), trading.SetupChange{
		Mode: domain.TradingMode(req.Mode), WalletID: domain.WalletID(req.WalletID), Confirmed: req.Confirm,
	})
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toTradingSetupDTO(t))
}

type walletCashDTO struct {
	// Cash is the wallet's pUSD on Polymarket's CLOB, what its live orders spend.
	Cash string `json:"cash" example:"152.25"`
} // @name WalletCash

// getWalletCash is a wallet's pUSD, for a wallet that can trade: what switching a
// workflow to live spends (D201).
//
//	@Summary	A wallet's cash
//	@ID			getWalletCash
//	@Tags		wallets
//	@Param		id	path		string	true	"Wallet ID"
//	@Success	200	{object}	walletCashDTO
//	@Failure	400	{object}	errorBody	"wallet_cannot_trade"
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	404	{object}	errorBody	"not_found"
//	@Failure	503	{object}	errorBody	"upstream_unavailable: Polymarket could not be reached"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/wallets/{id}/cash [get]
func (s *Server) getWalletCash(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	cash, err := s.trading.WalletCash(ctx, p, domain.WalletID(c.Param("id")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, walletCashDTO{Cash: cash.String()})
}

// cancelOrder cancels what is left of one of a workflow's resting orders: on paper at
// once, live on Polymarket, keeping what it filled.
//
//	@Summary	Cancel a resting order
//	@ID			cancelOrder
//	@Tags		trading
//	@Param		id		path		string	true	"Workflow ID"
//	@Param		order	path		string	true	"Order ID"
//	@Success	200		{object}	orderDTO
//	@Failure	401		{object}	errorBody	"unauthenticated"
//	@Failure	404		{object}	errorBody	"not_found"
//	@Failure	409		{object}	errorBody	"not_open: it no longer rests on the book"
//	@Failure	503		{object}	errorBody	"upstream_unavailable: Polymarket could not be reached"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Security	DeviceToken
//	@Router		/workflows/{id}/orders/{order}/cancel [post]
func (s *Server) cancelOrder(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	o, err := s.trading.Cancel(ctx, p, domain.WorkflowID(c.Param("id")), domain.OrderID(c.Param("order")))
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, toOrderDTO(o))
}

type killSwitchRequest struct {
	On bool `json:"on"`
} // @name KillSwitchRequest

type killSwitchDTO struct {
	On    bool       `json:"on"`
	Since *time.Time `json:"since,omitempty" validate:"optional" format:"date-time"`
	// Cancelled are the resting live orders it cancelled as it went on; Left those still
	// resting, Polymarket not cancelling them.
	Cancelled int `json:"cancelled"`
	Left      int `json:"left"`
} // @name KillSwitch

// setKillSwitch turns the user's kill switch on or off (D220). On, their workflows' live
// orders are refused and those resting on the book cancelled (D221); off, they trade
// live as before.
//
//	@Summary	Stop or resume live trading
//	@ID			setKillSwitch
//	@Tags		me
//	@Param		body	body		killSwitchRequest	true	"On or off"
//	@Param		reason	query		string	false	"Why, kept in the workflow's history (D433): a token's words, shown as such"
//	@Success	200		{object}	killSwitchDTO
//	@Failure	400		{object}	errorBody	"invalid_input"
//	@Failure	401		{object}	errorBody	"unauthenticated"
//	@Failure	403		{object}	errorBody	"step_up_required or step_up_invalid: a phone turning it off unsigned, or its signature refused"
//	@Failure	409		{object}	errorBody	"awaits_confirmation: a token's live action waits for its user to confirm it (D406)"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Security	DeviceToken
//	@Router		/me/kill-switch [put]
func (s *Server) setKillSwitch(ctx context.Context, c *app.RequestContext) {
	var req killSwitchRequest

	if err := decodeJSON(c, &req); err != nil {
		s.fail(ctx, c, err)
		return
	}

	// A phone's signature matters only to turn it off: refused, it is said so.
	if err := stepUpRefused(c); err != nil && !req.On {
		s.fail(ctx, c, err)
		return
	}

	p := reasoned(c)

	ks, err := s.trading.SetKillSwitch(ctx, p, req.On)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	c.JSON(http.StatusOK, killSwitchDTO{On: ks.On, Since: optionalTime(ks.Since), Cancelled: ks.Cancelled, Left: ks.Left})
}

type loggedOrderDTO struct {
	orderDTO

	// WorkflowID is the workflow it came from, and Workflow its name, or the one it had
	// when it was deleted, Deleted then.
	WorkflowID string `json:"workflowId"`
	Workflow   string `json:"workflow"`
	Deleted    bool   `json:"deleted"`
	WalletID   string `json:"walletId,omitempty" validate:"optional"`
	// Question and Outcome name its market and outcome, when known.
	Question string `json:"question,omitempty" validate:"optional"`
	Outcome  string `json:"outcome,omitempty" validate:"optional"`
} // @name LoggedOrder

type loggedOrderPage struct {
	Orders     []loggedOrderDTO `json:"orders"`
	NextCursor string           `json:"nextCursor,omitempty" validate:"optional"`
} // @name LoggedOrderPage

var orderStatuses = []domain.OrderStatus{
	domain.OrderFilled, domain.OrderPartial, domain.OrderOpen, domain.OrderCanceled, domain.OrderExpired,
	domain.OrderUnfilled, domain.OrderRefused, domain.OrderPending, domain.OrderFailed,
}

// orderLogFilter reads the log's filters from the query.
func orderLogFilter(c *app.RequestContext) (ports.OrderLogFilter, error) {
	page, err := pageFilter(c)
	if err != nil {
		return ports.OrderLogFilter{}, err
	}

	f := ports.OrderLogFilter{
		PageFilter: page, WalletID: domain.WalletID(c.Query("wallet")), WorkflowID: domain.WorkflowID(c.Query("workflow")),
		Status: domain.OrderStatus(c.Query("status")), By: c.Query("by"),
	}

	if f.Status != "" && !slices.Contains(orderStatuses, f.Status) {
		return ports.OrderLogFilter{}, fmt.Errorf("%w: no order status %q", domain.ErrInvalidInput, f.Status)
	}

	if !validBy(f.By) {
		return ports.OrderLogFilter{}, fmt.Errorf("%w: by is you, agent:<id> or token:<id>", domain.ErrInvalidInput)
	}

	return f, nil
}

func validBy(by string) bool {
	switch {
	case by == "" || by == ports.ByYou:
		return true
	case strings.HasPrefix(by, ports.ByGrant):
		return len(by) > len(ports.ByGrant)
	case strings.HasPrefix(by, ports.ByToken):
		return len(by) > len(ports.ByToken)
	}

	return false
}

// orderActorDTO is an agent or a token behind some of your orders, by its latest name.
type orderActorDTO struct {
	Kind string `json:"kind" enums:"agent,token"`
	// ID is the agent's grant, or the token: the log's by takes kind:id.
	ID   string `json:"id"`
	Name string `json:"name"`
} // @name OrderActor

type actorList struct {
	Actors []orderActorDTO `json:"actors"`
} // @name ActorList

// listOrderActors lists the agents and API tokens behind your live orders, each once, by
// its latest name: what the log filters by (D408).
//
//	@Summary	Who placed your live orders
//	@ID			listOrderActors
//	@Tags		trading
//	@Success	200	{object}	actorList
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/orders/actors [get]
func (s *Server) listOrderActors(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)

	actors, err := s.trading.OrderActors(ctx, p)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	out := actorList{Actors: make([]orderActorDTO, 0, len(actors))}
	for _, a := range actors {
		if dto := toActorDTO(a); dto != nil {
			out.Actors = append(out.Actors, orderActorDTO{Kind: dto.Kind, ID: dto.ID, Name: dto.Name})
		}
	}

	c.JSON(http.StatusOK, out)
}

func toLoggedOrderDTO(e trading.LogEntry) loggedOrderDTO {
	return loggedOrderDTO{
		orderDTO: toOrderDTO(e.PlacedOrder), WorkflowID: string(e.WorkflowID), Workflow: e.Workflow, Deleted: e.Deleted,
		WalletID: string(e.WalletID), Question: e.Question, Outcome: e.Outcome,
	}
}

// listLiveOrders lists your live orders, all your workflows', deleted ones' too (D228):
// the record of the real money they spent, the newest first.
//
//	@Summary	List your live orders
//	@ID			listLiveOrders
//	@Tags		trading
//	@Param		wallet		query		string	false	"Only those from this wallet"
//	@Param		workflow	query		string	false	"Only those of this workflow"
//	@Param		status		query		string	false	"Only those with this status"	Enums(filled,partial,open,canceled,expired,unfilled,refused,pending,failed)
//	@Param		by			query		string	false	"Only those behind which: you, agent:<id> or token:<id>, as the actors list gives them"
//	@Param		limit		query		int		false	"Page size"						minimum(1)
//	@Param		cursor		query		string	false	"nextCursor of the previous page"
//	@Success	200			{object}	loggedOrderPage
//	@Failure	400			{object}	errorBody	"invalid_input"
//	@Failure	401			{object}	errorBody	"unauthenticated"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/orders [get]
func (s *Server) listLiveOrders(ctx context.Context, c *app.RequestContext) {
	f, err := orderLogFilter(c)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	p, _ := principal(c)

	page, err := s.trading.OrderLog(ctx, p, f)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	out := loggedOrderPage{Orders: make([]loggedOrderDTO, len(page.Items)), NextCursor: page.NextCursor}
	for i, e := range page.Items {
		out.Orders[i] = toLoggedOrderDTO(e)
	}

	c.JSON(http.StatusOK, out)
}

// exportLiveOrders downloads your live orders as CSV, the newest 10,000 the filters keep,
// a row per order (D228).
//
//	@Summary	Download your live orders
//	@ID			exportLiveOrders
//	@Tags		trading
//	@Produce	text/csv
//	@Param		wallet		query		string	false	"Only those from this wallet"
//	@Param		workflow	query		string	false	"Only those of this workflow"
//	@Param		status		query		string	false	"Only those with this status"	Enums(filled,partial,open,canceled,expired,unfilled,refused,pending,failed)
//	@Param		by			query		string	false	"Only those behind which: you, agent:<id> or token:<id>, as the actors list gives them"
//	@Success	200			{string}	string	"CSV, a header row first"
//	@Failure	400			{object}	errorBody	"invalid_input"
//	@Failure	401			{object}	errorBody	"unauthenticated"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/orders/export [get]
func (s *Server) exportLiveOrders(ctx context.Context, c *app.RequestContext) {
	f, err := orderLogFilter(c)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	p, _ := principal(c)

	orders, err := s.trading.ExportOrders(ctx, p, f)
	if err != nil {
		s.fail(ctx, c, err)
		return
	}

	var buf bytes.Buffer

	w := csv.NewWriter(&buf)
	_ = w.Write([]string{
		"at", "workflow", "workflow_deleted", "wallet_id", "market", "outcome", "token_id", "side", "type", "post_only",
		"price", "shares", "dollars", "status", "filled_shares", "filled_dollars", "fees", "reason", "trader",
		"trader_label", "clob_id", "order_id", "by_kind", "by", "by_how",
	})

	for _, e := range orders {
		shares, dollars, fees := e.Totals()
		// Every text a spreadsheet could take for a formula, kept text: a token ID, say,
		// can be anything an item held (R14).
		_ = w.Write([]string{
			e.CreatedAt.UTC().Format(time.RFC3339), cell(e.Workflow), strconv.FormatBool(e.Deleted), cell(string(e.WalletID)),
			cell(e.Question), cell(e.Outcome), cell(string(e.TokenID)), string(e.Side), string(e.Type), strconv.FormatBool(e.PostOnly),
			e.Price.String(), e.Shares.String(), e.Dollars.String(), string(e.Status), shares.String(), dollars.String(),
			fees.String(), cell(e.Reason), cell(string(e.Trader)), cell(e.TraderLabel), cell(e.ClobID), cell(string(e.ID)),
			byKind(e.By), cell(e.By.Name), string(e.By.How),
		})
	}

	w.Flush()

	c.Header("Content-Disposition", `attachment; filename="live-orders.csv"`)
	c.Data(http.StatusOK, "text/csv; charset=utf-8", buf.Bytes())
}

// byKind is who placed an order, for the download: you, agent or token.
func byKind(a domain.Actor) string {
	switch {
	case a.IsUser():
		return "you"
	case a.GrantID != "":
		return "agent"
	}

	return "token"
}

// cell keeps text a spreadsheet would read as a formula, like =HYPERLINK(…), text.
func cell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}

	return s
}
