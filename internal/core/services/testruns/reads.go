package testruns

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// The ports nodes read through, each wrapping the real one: in a backtest they answer as
// of its simulated clock, from Past, hiding what was not known then; in a test run and a
// real run, as they always do. What a backtest cannot read as it was, it refuses rather
// than read as it is now.

// ErrNotInBacktest refuses a read a backtest has no past for.
var ErrNotInBacktest = errors.New("a backtest cannot read this as it was")

// pastOf is the backtest a run under ctx is one of: nil for a test run or a real run, an
// error for a sandbox these ports do not know.
func pastOf(ctx context.Context) (*Sandbox, error) {
	sb, err := in(ctx)
	if err != nil || sb == nil || sb.past == nil {
		return nil, err
	}

	return sb, nil
}

// reader is the reader a run under ctx reads through: the backtest's, as of its clock, or
// the real one. A backtest with none for it refuses, saying what.
func reader[T comparable](ctx context.Context, real T, past func(Past) T, what string) (T, error) {
	var none T

	sb, err := pastOf(ctx)

	switch {
	case err != nil:
		return none, err
	case sb == nil:
		return real, nil
	}

	if r := past(sb.past.past); r != none {
		return r, nil
	}

	return none, fmt.Errorf("%w: %s", ErrNotInBacktest, what)
}

var (
	_ ports.MarketReader       = Markets{}
	_ ports.EventReader        = Events{}
	_ ports.OrderBookReader    = BookReads{}
	_ ports.PriceHistoryReader = History{}
	_ ports.TradeReader        = Trades{}
	_ ports.PortfolioReader    = Portfolios{}
	_ ports.PositionReader     = Positions{}
	_ ports.AccountReader      = Account{}
	_ ports.WeatherReader      = Weather{}
)

// Markets reads markets, or in a backtest as they were: only those started by then, their
// results only after they closed.
type Markets struct{ Real ports.MarketReader }

func (m Markets) of(ctx context.Context) (ports.MarketReader, error) {
	return reader(ctx, m.Real, func(p Past) ports.MarketReader { return p.Markets }, "markets")
}

func (m Markets) ListMarkets(ctx context.Context, f ports.MarketFilter) (ports.Page[domain.Market], error) {
	r, err := m.of(ctx)
	if err != nil {
		return ports.Page[domain.Market]{}, err
	}

	return r.ListMarkets(ctx, f)
}

func (m Markets) GetMarket(ctx context.Context, id domain.MarketID) (domain.Market, error) {
	r, err := m.of(ctx)
	if err != nil {
		return domain.Market{}, err
	}

	return r.GetMarket(ctx, id)
}

func (m Markets) GetMarketBySlug(ctx context.Context, slug string) (domain.Market, error) {
	r, err := m.of(ctx)
	if err != nil {
		return domain.Market{}, err
	}

	return r.GetMarketBySlug(ctx, slug)
}

// Events reads events, or in a backtest as they were, as Markets does their markets.
type Events struct{ Real ports.EventReader }

func (e Events) of(ctx context.Context) (ports.EventReader, error) {
	return reader(ctx, e.Real, func(p Past) ports.EventReader { return p.Events }, "events")
}

func (e Events) ListEvents(ctx context.Context, f ports.EventFilter) (ports.Page[domain.Event], error) {
	r, err := e.of(ctx)
	if err != nil {
		return ports.Page[domain.Event]{}, err
	}

	return r.ListEvents(ctx, f)
}

func (e Events) GetEvent(ctx context.Context, id domain.EventID) (domain.Event, error) {
	r, err := e.of(ctx)
	if err != nil {
		return domain.Event{}, err
	}

	return r.GetEvent(ctx, id)
}

func (e Events) GetEventBySlug(ctx context.Context, slug string) (domain.Event, error) {
	r, err := e.of(ctx)
	if err != nil {
		return domain.Event{}, err
	}

	return r.GetEventBySlug(ctx, slug)
}

// BookReads reads order books, or in a backtest as they were: recorded best bids and asks
// where Polythought has them, else made of the historical price and the assumed spread.
type BookReads struct{ Real ports.OrderBookReader }

func (b BookReads) OrderBooks(ctx context.Context, tokens ...domain.TokenID) ([]domain.OrderBook, error) {
	r, err := reader(ctx, b.Real, func(p Past) ports.OrderBookReader { return p.Books }, "order books")
	if err != nil {
		return nil, err
	}

	return r.OrderBooks(ctx, tokens...)
}

// History reads price history, or in a backtest up to its clock, without the settlement
// point a resolved market's history ends with.
type History struct{ Real ports.PriceHistoryReader }

func (h History) PriceHistory(ctx context.Context, f ports.PriceHistoryFilter) (ports.Page[domain.PricePoint], error) {
	r, err := reader(ctx, h.Real, func(p Past) ports.PriceHistoryReader { return p.History }, "price history")
	if err != nil {
		return ports.Page[domain.PricePoint]{}, err
	}

	return r.PriceHistory(ctx, f)
}

// Trades reads trades, or in a backtest those up to its clock.
type Trades struct{ Real ports.TradeReader }

func (t Trades) Trades(ctx context.Context, f ports.TradeFilter) (ports.Page[domain.Trade], error) {
	r, err := reader(ctx, t.Real, func(p Past) ports.TradeReader { return p.Trades }, "trades")
	if err != nil {
		return ports.Page[domain.Trade]{}, err
	}

	return r.Trades(ctx, f)
}

// Weather reads forecasts and airports' reports, or in a backtest as they were: forecasts
// as issued by its clock, and reports up to it.
type Weather struct{ Real ports.WeatherReader }

func (w Weather) of(ctx context.Context) (ports.WeatherReader, error) {
	return reader(ctx, w.Real, func(p Past) ports.WeatherReader { return p.Weather }, "the weather")
}

func (w Weather) Forecast(ctx context.Context, q ports.ForecastQuery) (ports.Forecast, error) {
	r, err := w.of(ctx)
	if err != nil {
		return ports.Forecast{}, err
	}

	return r.Forecast(ctx, q)
}

func (w Weather) Observations(ctx context.Context, station string, hours int) ([]ports.Observation, error) {
	r, err := w.of(ctx)
	if err != nil {
		return nil, err
	}

	return r.Observations(ctx, station, hours)
}

// Portfolios reads what a trader's portfolio is worth, or in a backtest what it is worth
// now, held for the whole backtest, and flagged: what it was worth then is not known.
type Portfolios struct{ Real ports.PortfolioReader }

func (p Portfolios) PortfolioValue(ctx context.Context, wallet domain.WalletAddress) (decimal.Decimal, error) {
	r, err := reader(ctx, p.Real, func(p Past) ports.PortfolioReader { return p.Portfolios }, "a portfolio's value")
	if err != nil {
		return decimal.Zero, err
	}

	return r.PortfolioValue(ctx, wallet)
}

// Positions reads a wallet's positions, or in a backtest the backtest's own holdings for
// the owner's wallets, and anyone else's as they were then, rebuilt from their trades.
type Positions struct{ Real ports.PositionReader }

func (p Positions) Positions(ctx context.Context, f ports.PositionFilter) (ports.Page[domain.Position], error) {
	sb, err := pastOf(ctx)

	switch {
	case err != nil:
		return ports.Page[domain.Position]{}, err
	case sb == nil:
		return p.Real.Positions(ctx, f)
	}

	owned := false
	if sb.past.past.Owned != nil && f.Wallet != "" {
		if owned, err = sb.past.past.Owned(ctx, ports.UserOf(ctx), f.Wallet); err != nil {
			return ports.Page[domain.Position]{}, err
		}
	}

	switch {
	case owned:
	case f.Wallet == "":
		return ports.Page[domain.Position]{}, fmt.Errorf("%w: a market's holders are known only as they are now: "+
			"name a wallet", ErrNotInBacktest)
	case sb.past.past.Positions != nil:
		return sb.past.past.Positions.Positions(ctx, f)
	default:
		return ports.Page[domain.Position]{}, fmt.Errorf("%w: a wallet's positions are known only as they are now, "+
			"and only your own wallets read as the backtest's account", ErrNotInBacktest)
	}

	_, holdings := sb.Account(ctx)

	var out []domain.Position

	for _, h := range holdings {
		if len(f.MarketIDs) > 0 && !slices.Contains(f.MarketIDs, h.MarketID) {
			continue
		}

		pos := domain.Position{
			Wallet: f.Wallet, MarketID: h.MarketID, TokenID: h.TokenID, Size: h.Shares, RealizedPnL: h.Realized,
		}

		if h.Shares.IsPositive() {
			pos.AvgPrice = h.Cost.DivRound(h.Shares, 6)
		}

		if price, ok := sb.price(ctx, h.TokenID); ok {
			pos.CurrentPrice, pos.Value = price, h.Shares.Mul(price)
			pos.UnrealizedPnL = pos.Value.Sub(h.Cost)
		}

		out = append(out, pos)
	}

	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}

	return ports.Page[domain.Position]{Items: out}, nil
}

// price is a token's price at the backtest's clock: the middle of its book then.
func (s *Sandbox) price(ctx context.Context, token domain.TokenID) (decimal.Decimal, bool) {
	if s.past.past.Books == nil {
		return decimal.Zero, false
	}

	books, err := s.past.past.Books.OrderBooks(ctx, token)
	if err != nil || len(books) == 0 {
		return decimal.Zero, false
	}

	return books[0].Mid()
}

// Account reads a wallet's own exchange account, or in a backtest the backtest's paper
// account: its cash, and its orders resting on the book.
type Account struct{ Real ports.AccountReader }

func (a Account) VerifyCredentials(ctx context.Context, creds domain.PolymarketCredentials) error {
	sb, err := pastOf(ctx)

	switch {
	case err != nil:
		return err
	case sb != nil:
		return nil
	}

	return a.Real.VerifyCredentials(ctx, creds)
}

func (a Account) OpenOrders(ctx context.Context, creds domain.PolymarketCredentials, f ports.OrderFilter) (ports.Page[domain.Order], error) {
	sb, err := pastOf(ctx)

	switch {
	case err != nil:
		return ports.Page[domain.Order]{}, err
	case sb == nil:
		return a.Real.OpenOrders(ctx, creds, f)
	}

	var out []domain.Order

	for _, o := range sb.ledger.ordersWhere(func(o domain.PlacedOrder) bool {
		return o.Status == domain.OrderOpen && (f.MarketID == "" || o.MarketID == f.MarketID) && (f.TokenID == "" || o.TokenID == f.TokenID)
	}) {
		filled, _, _ := o.Totals()
		out = append(out, domain.Order{
			ID: string(o.ID), MarketID: o.MarketID, TokenID: o.TokenID, Side: o.Side, Price: o.Price, Size: o.Shares,
			Filled: filled, Status: "live", Type: string(o.Type), CreatedAt: o.CreatedAt, ExpiresAt: o.Expires,
		})
	}

	return ports.Page[domain.Order]{Items: out}, nil
}

func (a Account) CollateralBalance(ctx context.Context, creds domain.PolymarketCredentials) (decimal.Decimal, error) {
	sb, err := pastOf(ctx)

	switch {
	case err != nil:
		return decimal.Zero, err
	case sb == nil:
		return a.Real.CollateralBalance(ctx, creds)
	}

	cash, _ := sb.Account(ctx)

	return cash, nil
}
