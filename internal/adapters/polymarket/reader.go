package polymarket

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	pm "github.com/lein3000zzz/polythought-go/pkg/clients/polymarket"
)

var (
	_ ports.MarketReader       = (*Reader)(nil)
	_ ports.EventReader        = (*Reader)(nil)
	_ ports.OrderBookReader    = (*Reader)(nil)
	_ ports.TradeReader        = (*Reader)(nil)
	_ ports.PositionReader     = (*Reader)(nil)
	_ ports.PriceHistoryReader = (*Reader)(nil)
)

// historyIntervalAll asks the Data API for the whole price history.
const historyIntervalAll = "max"

// Reader serves the read ports from the Gamma, CLOB and Data clients.
type Reader struct {
	gamma pm.GammaClient
	clob  pm.ClobClient
	data  pm.DataClient
	now   func() time.Time
}

func NewReader(gamma pm.GammaClient, clob pm.ClobClient, data pm.DataClient) *Reader {
	return &Reader{gamma: gamma, clob: clob, data: data, now: time.Now}
}

// ListMarkets gives as many markets as the filter's Limit asks, a page of Gamma's at a time:
// Gamma gives at most 100 a request, whatever the limit.
func (r *Reader) ListMarkets(ctx context.Context, f ports.MarketFilter) (ports.Page[domain.Market], error) {
	page, err := filled(ctx, f.Limit, f.Cursor, func(cursor string, n int) (pm.Page[pm.Market], error) {
		return r.gamma.ListMarkets(ctx, pm.MarketsQuery{
			Limit:        n,
			AfterCursor:  cursor,
			Closed:       f.Closed,
			TagIDs:       f.TagIDs,
			ConditionIDs: toStrings(f.MarketIDs),
			Slugs:        f.Slugs,
			TokenIDs:     toStrings(f.TokenIDs),
			EndDateMin:   f.EndsAfter,
			EndDateMax:   f.EndsBefore,
			StartDateMin: f.StartsAfter,
			StartDateMax: f.StartsBefore,
			LiquidityMin: f.MinLiquidity,
			LiquidityMax: f.MaxLiquidity,
			VolumeMin:    f.MinVolume,
			VolumeMax:    f.MaxVolume,
		})
	})
	if err != nil {
		return ports.Page[domain.Market]{}, err
	}

	return mapPage(page, toMarket), nil
}

// GetMarket filters by condition ID: Gamma has no direct lookup for it. Gamma's default
// hides most closed markets even when filtering by ID, so a miss is retried with closed=true.
func (r *Reader) GetMarket(ctx context.Context, id domain.MarketID) (domain.Market, error) {
	closed := true

	for _, filter := range []*bool{nil, &closed} {
		page, err := r.gamma.ListMarkets(ctx, pm.MarketsQuery{ConditionIDs: []string{string(id)}, Closed: filter, Limit: 1, IncludeTags: true})
		if err != nil {
			return domain.Market{}, err
		}

		if len(page.Items) > 0 {
			return toMarket(page.Items[0]), nil
		}
	}

	return domain.Market{}, fmt.Errorf("market %s: %w", id, domain.ErrNotFound)
}

func (r *Reader) GetMarketBySlug(ctx context.Context, slug string) (domain.Market, error) {
	m, err := r.gamma.GetMarketBySlug(ctx, slug)
	if err != nil {
		return domain.Market{}, notFound(err)
	}

	return toMarket(m), nil
}

// ListEvents gives as many events as the filter's Limit asks, a page of Gamma's at a time.
func (r *Reader) ListEvents(ctx context.Context, f ports.EventFilter) (ports.Page[domain.Event], error) {
	page, err := filled(ctx, f.Limit, f.Cursor, func(cursor string, n int) (pm.Page[pm.Event], error) {
		return r.gamma.ListEvents(ctx, pm.EventsQuery{
			Limit:       n,
			AfterCursor: cursor,
			Closed:      f.Closed,
			Featured:    f.Featured,
			TitleSearch: f.Title,
		})
	})
	if err != nil {
		return ports.Page[domain.Event]{}, err
	}

	return mapPage(page, toEvent), nil
}

func (r *Reader) GetEvent(ctx context.Context, id domain.EventID) (domain.Event, error) {
	e, err := r.gamma.GetEvent(ctx, string(id))
	if err != nil {
		return domain.Event{}, notFound(err)
	}

	return toEvent(e), nil
}

func (r *Reader) GetEventBySlug(ctx context.Context, slug string) (domain.Event, error) {
	e, err := r.gamma.GetEventBySlug(ctx, slug)
	if err != nil {
		return domain.Event{}, notFound(err)
	}

	return toEvent(e), nil
}

func (r *Reader) OrderBooks(ctx context.Context, tokenIDs ...domain.TokenID) ([]domain.OrderBook, error) {
	books, err := r.clob.GetOrderBooks(ctx, toStrings(tokenIDs)...)
	if err != nil {
		return nil, err
	}

	return mapSlice(books, toOrderBook), nil
}

// Trades reads the Data API's trades. Its start and end bind a wallet's trades only: a
// market's are served over a fixed three years, newest first, whatever they say, so a
// window without a wallet is found by paging back to it (windowTrades).
func (r *Reader) Trades(ctx context.Context, f ports.TradeFilter) (ports.Page[domain.Trade], error) {
	var takerOnly *bool
	if f.Makers {
		takerOnly = new(false)
	}

	q := pm.TradesQuery{
		TakerOnly:  takerOnly,
		User:       string(f.Wallet),
		Conditions: toStrings(f.MarketIDs),
		Side:       fromSide(f.Side),
	}

	if f.Wallet == "" && (!f.Since.IsZero() || !f.Until.IsZero()) {
		return r.windowTrades(ctx, q, f)
	}

	q.Start, q.End = unixOrZero(f.Since), unixOrZero(f.Until)

	page, err := filled(ctx, f.Limit, f.Cursor, func(cursor string, n int) (pm.Page[pm.Trade], error) {
		q.Limit, q.Cursor = n, cursor
		return r.data.Trades(ctx, q)
	})
	if err != nil {
		return ports.Page[domain.Trade]{}, err
	}

	return mapPage(page, toTrade), nil
}

func (r *Reader) Positions(ctx context.Context, f ports.PositionFilter) (ports.Page[domain.Position], error) {
	page, err := filled(ctx, f.Limit, f.Cursor, func(cursor string, n int) (pm.Page[pm.Position], error) {
		return r.data.Positions(ctx, pm.PositionsQuery{
			User:       string(f.Wallet),
			Conditions: toStrings(f.MarketIDs),
			Limit:      n,
			Cursor:     cursor,
		})
	})
	if err != nil {
		return ports.Page[domain.Position]{}, err
	}

	return mapPage(page, toPosition), nil
}

// PriceHistory maps a time range onto the Data API. A range with a start is read 15 days
// at a time, the most the API serves from start to end (historyWindow). One without asks
// for the whole history, and drops what comes from Until on.
func (r *Reader) PriceHistory(ctx context.Context, f ports.PriceHistoryFilter) (ports.Page[domain.PricePoint], error) {
	q := pm.PriceHistoryQuery{
		TokenID:       string(f.TokenID),
		BucketSeconds: int(f.Bucket / time.Second),
	}

	if !f.Since.IsZero() {
		return r.historyWindow(ctx, q, f)
	}

	q.Interval, q.Limit, q.Cursor = historyIntervalAll, f.Limit, f.Cursor

	page, err := r.data.PriceHistory(ctx, q)
	if err != nil {
		return ports.Page[domain.PricePoint]{}, err
	}

	if !f.Until.IsZero() {
		// Oldest first: a point from Until on ends the range, and the pages after it.
		if i := slices.IndexFunc(page.Items, func(p pm.PricePoint) bool { return !time.Unix(p.Timestamp, 0).Before(f.Until) }); i >= 0 {
			page.Items, page.NextCursor = page.Items[:i], ""
		}
	}

	out := mapPage(page, toPricePoint)

	// The settlement point comes last, on the last page.
	if last := len(page.Items) - 1; page.NextCursor == "" && last >= 0 && page.Items[last].ResolutionSeconds == 0 {
		out.Items[last].Settlement = true
	}

	return out, nil
}

// notFound makes client not-found errors match domain.ErrNotFound, keeping the original.
func notFound(err error) error {
	if errors.Is(err, pm.ErrNotFound) {
		return fmt.Errorf("%w: %w", domain.ErrNotFound, err)
	}

	return err
}

func mapSlice[S, D any](in []S, f func(S) D) []D {
	out := make([]D, len(in))
	for i, v := range in {
		out[i] = f(v)
	}

	return out
}

// filled is a list's pages from cursor until it holds limit items or the list ends: an API
// gives at most so many a request, Gamma 100, whatever the limit, and says where the next
// page starts. Each request asks for what is still missing; the page's cursor is where the
// last one ended. A limit of 0 is the API's own one page.
func filled[T any](ctx context.Context, limit int, cursor string, fetch func(cursor string, n int) (pm.Page[T], error)) (pm.Page[T], error) {
	page, err := fetch(cursor, limit)
	if err != nil || limit <= 0 {
		return page, err
	}

	for len(page.Items) < limit && page.NextCursor != "" {
		if err := ctx.Err(); err != nil {
			return pm.Page[T]{}, err
		}

		next, err := fetch(page.NextCursor, limit-len(page.Items))
		if err != nil {
			return pm.Page[T]{}, err
		}

		page.Items = append(page.Items, next.Items...)
		page.NextCursor = next.NextCursor

		if len(next.Items) == 0 {
			break // a cursor that gives nothing: no more to have
		}
	}

	return page, nil
}

func mapPage[S, D any](p pm.Page[S], f func(S) D) ports.Page[D] {
	return ports.Page[D]{Items: mapSlice(p.Items, f), NextCursor: p.NextCursor}
}

var _ ports.TradingRulesReader = (*Reader)(nil)

// TradingRules reads the CLOB's market info: tick size, minimum size and fee schedule.
func (r *Reader) TradingRules(ctx context.Context, market domain.MarketID) (domain.TradingRules, error) {
	info, err := r.clob.GetMarketInfo(ctx, string(market))
	if err != nil {
		return domain.TradingRules{}, err
	}

	return domain.TradingRules{
		MarketID:     market,
		TickSize:     info.MinTickSize,
		MinOrderSize: info.MinOrderSize,
		Fees:         domain.FeeSchedule{Rate: info.Fees.Rate, Exponent: info.Fees.Exponent},
		NegRisk:      info.NegRisk,
	}, nil
}

var _ ports.PortfolioReader = (*Reader)(nil)

func (r *Reader) PortfolioValue(ctx context.Context, wallet domain.WalletAddress) (decimal.Decimal, error) {
	return r.data.Value(ctx, string(wallet))
}
