package polymarket

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	polymarketmocks "github.com/lein3000zzz/polythought-go/internal/mocks/polymarket"
	pm "github.com/lein3000zzz/polythought-go/pkg/clients/polymarket"
)

type clientMocks struct {
	gamma *polymarketmocks.MockGammaClient
	clob  *polymarketmocks.MockClobClient
	data  *polymarketmocks.MockDataClient
}

var errUpstream = errors.New("upstream down")

func TestReader(t *testing.T) {
	closed := true
	since := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	until := time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)

	apiMarket := pm.Market{ConditionID: "0xc", Slug: "s", Outcomes: []string{"Yes"}, ClobTokenIDs: []string{"t1"}}

	tests := []struct {
		name    string
		setup   func(m clientMocks)
		call    func(ctx context.Context, r *Reader) (any, error)
		want    any
		wantErr error
	}{
		{
			name: "list markets maps filter and page",
			setup: func(m clientMocks) {
				m.gamma.EXPECT().ListMarkets(mock.Anything, pm.MarketsQuery{
					Limit: 1, AfterCursor: "cur", Closed: &closed,
					TagIDs: []string{"tag"}, ConditionIDs: []string{"0xa", "0xb"}, Slugs: []string{"s"}, TokenIDs: []string{"t1"},
				}).Return(pm.Page[pm.Market]{Items: []pm.Market{apiMarket}, NextCursor: "next"}, nil)
			},
			call: func(ctx context.Context, r *Reader) (any, error) {
				return r.ListMarkets(ctx, ports.MarketFilter{
					Limit: 1, Cursor: "cur", Closed: &closed,
					MarketIDs: []domain.MarketID{"0xa", "0xb"}, Slugs: []string{"s"}, TagIDs: []string{"tag"},
					TokenIDs: []domain.TokenID{"t1"},
				})
			},
			want: ports.Page[domain.Market]{Items: []domain.Market{toMarket(apiMarket)}, NextCursor: "next"},
		},
		{
			name: "list markets maps dates, liquidity and volume",
			setup: func(m clientMocks) {
				m.gamma.EXPECT().ListMarkets(mock.Anything, pm.MarketsQuery{
					Limit: 5, EndDateMin: since, EndDateMax: until, StartDateMin: since.AddDate(0, -1, 0), StartDateMax: since,
					LiquidityMin: decimal.NewFromInt(5000), LiquidityMax: decimal.NewFromInt(90000),
					VolumeMin: decimal.NewFromInt(25000), VolumeMax: decimal.NewFromInt(1000000),
				}).Return(pm.Page[pm.Market]{Items: []pm.Market{apiMarket}}, nil)
			},
			call: func(ctx context.Context, r *Reader) (any, error) {
				return r.ListMarkets(ctx, ports.MarketFilter{
					Limit: 5, EndsAfter: since, EndsBefore: until, StartsAfter: since.AddDate(0, -1, 0), StartsBefore: since,
					MinLiquidity: decimal.NewFromInt(5000), MaxLiquidity: decimal.NewFromInt(90000),
					MinVolume: decimal.NewFromInt(25000), MaxVolume: decimal.NewFromInt(1000000),
				})
			},
			want: ports.Page[domain.Market]{Items: []domain.Market{toMarket(apiMarket)}},
		},
		{
			name: "get market finds an open market in one lookup",
			setup: func(m clientMocks) {
				m.gamma.EXPECT().ListMarkets(mock.Anything, pm.MarketsQuery{ConditionIDs: []string{"0xc"}, Limit: 1, IncludeTags: true}).
					Return(pm.Page[pm.Market]{Items: []pm.Market{apiMarket}}, nil).Once()
			},
			call: func(ctx context.Context, r *Reader) (any, error) { return r.GetMarket(ctx, "0xc") },
			want: toMarket(apiMarket),
		},
		{
			name: "get market retries a miss among closed markets",
			setup: func(m clientMocks) {
				m.gamma.EXPECT().ListMarkets(mock.Anything, pm.MarketsQuery{ConditionIDs: []string{"0xc"}, Limit: 1, IncludeTags: true}).
					Return(pm.Page[pm.Market]{}, nil).Once()
				m.gamma.EXPECT().ListMarkets(mock.Anything, pm.MarketsQuery{ConditionIDs: []string{"0xc"}, Closed: &closed, Limit: 1, IncludeTags: true}).
					Return(pm.Page[pm.Market]{Items: []pm.Market{apiMarket}}, nil).Once()
			},
			call: func(ctx context.Context, r *Reader) (any, error) { return r.GetMarket(ctx, "0xc") },
			want: toMarket(apiMarket),
		},
		{
			name: "get market with no match anywhere is not found",
			setup: func(m clientMocks) {
				m.gamma.EXPECT().ListMarkets(mock.Anything, mock.Anything).Return(pm.Page[pm.Market]{}, nil).Twice()
			},
			call:    func(ctx context.Context, r *Reader) (any, error) { return r.GetMarket(ctx, "0xmissing") },
			wantErr: domain.ErrNotFound,
		},
		{
			name: "get market stops on a client error",
			setup: func(m clientMocks) {
				m.gamma.EXPECT().ListMarkets(mock.Anything, mock.Anything).Return(pm.Page[pm.Market]{}, errUpstream).Once()
			},
			call:    func(ctx context.Context, r *Reader) (any, error) { return r.GetMarket(ctx, "0xc") },
			wantErr: errUpstream,
		},
		{
			name: "get market by slug",
			setup: func(m clientMocks) {
				m.gamma.EXPECT().GetMarketBySlug(mock.Anything, "s").Return(apiMarket, nil)
			},
			call: func(ctx context.Context, r *Reader) (any, error) { return r.GetMarketBySlug(ctx, "s") },
			want: toMarket(apiMarket),
		},
		{
			name: "client not found becomes domain not found",
			setup: func(m clientMocks) {
				m.gamma.EXPECT().GetMarketBySlug(mock.Anything, "gone").Return(pm.Market{}, pm.ErrNotFound)
			},
			call:    func(ctx context.Context, r *Reader) (any, error) { return r.GetMarketBySlug(ctx, "gone") },
			wantErr: domain.ErrNotFound,
		},
		{
			name: "other client errors pass through",
			setup: func(m clientMocks) {
				m.gamma.EXPECT().GetEvent(mock.Anything, "7").Return(pm.Event{}, errUpstream)
			},
			call:    func(ctx context.Context, r *Reader) (any, error) { return r.GetEvent(ctx, "7") },
			wantErr: errUpstream,
		},
		{
			name: "list events maps filter",
			setup: func(m clientMocks) {
				m.gamma.EXPECT().ListEvents(mock.Anything, pm.EventsQuery{
					Limit: 5, AfterCursor: "c", Closed: &closed, Featured: &closed, TitleSearch: "btc",
				}).Return(pm.Page[pm.Event]{Items: []pm.Event{{ID: "1"}}}, nil)
			},
			call: func(ctx context.Context, r *Reader) (any, error) {
				return r.ListEvents(ctx, ports.EventFilter{Limit: 5, Cursor: "c", Closed: &closed, Featured: &closed, Title: "btc"})
			},
			want: ports.Page[domain.Event]{Items: []domain.Event{toEvent(pm.Event{ID: "1"})}},
		},
		{
			name: "get event by slug",
			setup: func(m clientMocks) {
				m.gamma.EXPECT().GetEventBySlug(mock.Anything, "e").Return(pm.Event{ID: "7"}, nil)
			},
			call: func(ctx context.Context, r *Reader) (any, error) { return r.GetEventBySlug(ctx, "e") },
			want: toEvent(pm.Event{ID: "7"}),
		},
		{
			name: "order books are sorted best first",
			setup: func(m clientMocks) {
				m.clob.EXPECT().GetOrderBooks(mock.Anything, []string{"t1"}).Return([]pm.OrderBook{{
					Market: "0xc", AssetID: "t1", Timestamp: "1791450379907", TickSize: dec("0.01"),
					Bids: []pm.PriceLevel{{Price: dec("0.1"), Size: dec("5")}, {Price: dec("0.2"), Size: dec("6")}},
					Asks: []pm.PriceLevel{{Price: dec("0.4"), Size: dec("7")}, {Price: dec("0.3"), Size: dec("8")}},
				}}, nil)
			},
			call: func(ctx context.Context, r *Reader) (any, error) { return r.OrderBooks(ctx, "t1") },
			want: []domain.OrderBook{{
				MarketID: "0xc", TokenID: "t1", TickSize: dec("0.01"), At: time.UnixMilli(1791450379907).UTC(),
				Bids: []domain.Level{{Price: dec("0.2"), Size: dec("6")}, {Price: dec("0.1"), Size: dec("5")}},
				Asks: []domain.Level{{Price: dec("0.3"), Size: dec("8")}, {Price: dec("0.4"), Size: dec("7")}},
			}},
		},
		{
			name: "trades map filter and rows",
			setup: func(m clientMocks) {
				m.data.EXPECT().Trades(mock.Anything, pm.TradesQuery{
					User: "0xw", Conditions: []string{"0xc"}, Side: pm.SideSell, TakerOnly: new(false),
					Start: since.Unix(), End: until.Unix(), Limit: 1, Cursor: "c",
				}).Return(pm.Page[pm.Trade]{Items: []pm.Trade{{
					ProxyWallet: "0xw", Side: pm.SideSell, TokenID: "t1", ConditionID: "0xc",
					Price: dec("0.5"), Size: dec("10"), Timestamp: 1791450374, Outcome: "No", TransactionHash: "0xh",
					Title: "Will it?", Slug: "will-it", EventSlug: "it", Name: "BOOOST",
				}}, NextCursor: "n"}, nil)
			},
			call: func(ctx context.Context, r *Reader) (any, error) {
				return r.Trades(ctx, ports.TradeFilter{
					Wallet: "0xw", MarketIDs: []domain.MarketID{"0xc"}, Side: domain.SideSell,
					Since: since, Until: until, Limit: 1, Cursor: "c", Makers: true,
				})
			},
			want: ports.Page[domain.Trade]{Items: []domain.Trade{{
				MarketID: "0xc", TokenID: "t1", Outcome: "No", Side: domain.SideSell, Price: dec("0.5"), Size: dec("10"),
				Wallet: "0xw", At: time.Unix(1791450374, 0).UTC(), TxHash: "0xh",
				Title: "Will it?", Slug: "will-it", EventSlug: "it", Name: "BOOOST",
			}}, NextCursor: "n"},
		},
		{
			name: "unbounded trades send no time range",
			setup: func(m clientMocks) {
				m.data.EXPECT().Trades(mock.Anything, pm.TradesQuery{}).Return(pm.Page[pm.Trade]{}, nil)
			},
			call: func(ctx context.Context, r *Reader) (any, error) { return r.Trades(ctx, ports.TradeFilter{}) },
			want: ports.Page[domain.Trade]{Items: []domain.Trade{}},
		},
		{
			name: "trading rules from the CLOB's market info",
			setup: func(m clientMocks) {
				m.clob.EXPECT().GetMarketInfo(mock.Anything, "0xc").Return(pm.MarketInfo{
					ConditionID: "0xc", MinTickSize: dec("0.01"), MinOrderSize: dec("5"),
					Fees: pm.MarketInfoFees{Rate: dec("0.04"), Exponent: dec("1"), TakerOnly: true},
				}, nil)
			},
			call: func(ctx context.Context, r *Reader) (any, error) { return r.TradingRules(ctx, "0xc") },
			want: domain.TradingRules{
				MarketID: "0xc", TickSize: dec("0.01"), MinOrderSize: dec("5"),
				Fees: domain.FeeSchedule{Rate: dec("0.04"), Exponent: dec("1")},
			},
		},
		{
			name: "positions",
			setup: func(m clientMocks) {
				m.data.EXPECT().Positions(mock.Anything, pm.PositionsQuery{User: "0xw", Limit: 2}).
					Return(pm.Page[pm.Position]{Items: []pm.Position{{
						ProxyWallet: "0xw", ConditionID: "0xc", TokenID: "t1", Outcome: "Yes", Title: "Will it rain?",
						CurrentSize: dec("100"), AvgPrice: dec("0.2"), CurrentPrice: dec("0.3"), CurrentValue: dec("30"),
						RealizedPnl: dec("1"), UnrealizedPnl: dec("10"), Redeemable: true,
					}}}, nil)
			},
			call: func(ctx context.Context, r *Reader) (any, error) {
				return r.Positions(ctx, ports.PositionFilter{Wallet: "0xw", Limit: 2})
			},
			want: ports.Page[domain.Position]{Items: []domain.Position{{
				Wallet: "0xw", MarketID: "0xc", TokenID: "t1", Title: "Will it rain?", Outcome: "Yes",
				Size: dec("100"), AvgPrice: dec("0.2"), CurrentPrice: dec("0.3"), Value: dec("30"),
				RealizedPnL: dec("1"), UnrealizedPnL: dec("10"), Redeemable: true,
			}}},
		},
		{
			name: "price history without a range asks for everything",
			setup: func(m clientMocks) {
				m.data.EXPECT().PriceHistory(mock.Anything, pm.PriceHistoryQuery{TokenID: "t1", Interval: "max", BucketSeconds: 3600}).
					Return(pm.Page[pm.PricePoint]{Items: []pm.PricePoint{{Timestamp: 1791450000, Price: dec("0.42"), ResolutionSeconds: 3600}}}, nil)
			},
			call: func(ctx context.Context, r *Reader) (any, error) {
				return r.PriceHistory(ctx, ports.PriceHistoryFilter{TokenID: "t1", Bucket: time.Hour})
			},
			want: ports.Page[domain.PricePoint]{Items: []domain.PricePoint{{At: time.Unix(1791450000, 0).UTC(), Price: dec("0.42"), Bucket: time.Hour}}},
		},
		{
			name: "price history with a closed range",
			setup: func(m clientMocks) {
				m.data.EXPECT().PriceHistory(mock.Anything, pm.PriceHistoryQuery{TokenID: "t1", Start: since.Unix(), End: until.Unix()}).
					Return(pm.Page[pm.PricePoint]{}, nil)
			},
			call: func(ctx context.Context, r *Reader) (any, error) {
				return r.PriceHistory(ctx, ports.PriceHistoryFilter{TokenID: "t1", Since: since, Until: until})
			},
			want: ports.Page[domain.PricePoint]{Items: []domain.PricePoint{}},
		},
		{
			name: "price history since a time runs until now",
			setup: func(m clientMocks) {
				m.data.EXPECT().PriceHistory(mock.Anything, pm.PriceHistoryQuery{TokenID: "t1", Start: since.Unix(), End: now.Unix()}).
					Return(pm.Page[pm.PricePoint]{}, nil)
			},
			call: func(ctx context.Context, r *Reader) (any, error) {
				return r.PriceHistory(ctx, ports.PriceHistoryFilter{TokenID: "t1", Since: since})
			},
			want: ports.Page[domain.PricePoint]{Items: []domain.PricePoint{}},
		},
		{
			name: "price history until a time asks for all of it and ends at that time",
			setup: func(m clientMocks) {
				m.data.EXPECT().PriceHistory(mock.Anything, pm.PriceHistoryQuery{TokenID: "t1", Interval: "max", Limit: 5}).
					Return(pm.Page[pm.PricePoint]{Items: []pm.PricePoint{
						{Timestamp: until.Unix() - 60, Price: dec("0.4"), ResolutionSeconds: 60},
						{Timestamp: until.Unix(), Price: dec("0.5"), ResolutionSeconds: 60},
						{Timestamp: until.Unix() + 60, Price: dec("0.6"), ResolutionSeconds: 60},
					}, NextCursor: "more"}, nil)
			},
			call: func(ctx context.Context, r *Reader) (any, error) {
				return r.PriceHistory(ctx, ports.PriceHistoryFilter{TokenID: "t1", Until: until, Limit: 5})
			},
			want: ports.Page[domain.PricePoint]{Items: []domain.PricePoint{{At: time.Unix(until.Unix()-60, 0).UTC(), Price: dec("0.4"), Bucket: time.Minute}}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := clientMocks{
				gamma: polymarketmocks.NewMockGammaClient(t),
				clob:  polymarketmocks.NewMockClobClient(t),
				data:  polymarketmocks.NewMockDataClient(t),
			}
			tt.setup(m)

			r := NewReader(m.gamma, m.clob, m.data)
			r.now = func() time.Time { return now }

			got, err := tt.call(context.Background(), r)

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// Gamma gives at most 100 a request, whatever the limit: the reader pages until it has the
// limit, or the list ends, each request asking for what is still missing.
func TestReaderPages(t *testing.T) {
	ctx := context.Background()

	markets := func(from, n int) []pm.Market {
		out := make([]pm.Market, n)
		for i := range out {
			out[i] = pm.Market{ConditionID: fmt.Sprintf("0x%d", from+i)}
		}

		return out
	}

	setup := func(t *testing.T) (*Reader, *polymarketmocks.MockGammaClient) {
		t.Helper()

		gamma := polymarketmocks.NewMockGammaClient(t)

		return NewReader(gamma, polymarketmocks.NewMockClobClient(t), polymarketmocks.NewMockDataClient(t)), gamma
	}

	t.Run("a limit past a page, filled from the pages after it", func(t *testing.T) {
		r, gamma := setup(t)
		gamma.EXPECT().ListMarkets(mock.Anything, pm.MarketsQuery{Limit: 250}).Return(pm.Page[pm.Market]{Items: markets(0, 100), NextCursor: "c1"}, nil).Once()
		gamma.EXPECT().ListMarkets(mock.Anything, pm.MarketsQuery{Limit: 150, AfterCursor: "c1"}).Return(pm.Page[pm.Market]{Items: markets(100, 100), NextCursor: "c2"}, nil).Once()
		gamma.EXPECT().ListMarkets(mock.Anything, pm.MarketsQuery{Limit: 50, AfterCursor: "c2"}).Return(pm.Page[pm.Market]{Items: markets(200, 50), NextCursor: "c3"}, nil).Once()

		got, err := r.ListMarkets(ctx, ports.MarketFilter{Limit: 250})
		require.NoError(t, err)
		assert.Len(t, got.Items, 250)
		assert.Equal(t, domain.MarketID("0x249"), got.Items[249].ID)
		assert.Equal(t, "c3", got.NextCursor, "where the next page starts")
	})

	t.Run("the list ending first", func(t *testing.T) {
		r, gamma := setup(t)
		gamma.EXPECT().ListMarkets(mock.Anything, pm.MarketsQuery{Limit: 500}).Return(pm.Page[pm.Market]{Items: markets(0, 100), NextCursor: "c1"}, nil).Once()
		gamma.EXPECT().ListMarkets(mock.Anything, pm.MarketsQuery{Limit: 400, AfterCursor: "c1"}).Return(pm.Page[pm.Market]{Items: markets(100, 30)}, nil).Once()

		got, err := r.ListMarkets(ctx, ports.MarketFilter{Limit: 500})
		require.NoError(t, err)
		assert.Len(t, got.Items, 130)
		assert.Empty(t, got.NextCursor)
	})

	t.Run("a cursor that gives nothing ends it", func(t *testing.T) {
		r, gamma := setup(t)
		gamma.EXPECT().ListEvents(mock.Anything, pm.EventsQuery{Limit: 300, TitleSearch: "rain"}).Return(pm.Page[pm.Event]{Items: []pm.Event{{ID: "e1"}}, NextCursor: "c1"}, nil).Once()
		gamma.EXPECT().ListEvents(mock.Anything, pm.EventsQuery{Limit: 299, AfterCursor: "c1", TitleSearch: "rain"}).Return(pm.Page[pm.Event]{NextCursor: "c2"}, nil).Once()

		got, err := r.ListEvents(ctx, ports.EventFilter{Limit: 300, Title: "rain"})
		require.NoError(t, err)
		assert.Len(t, got.Items, 1)
	})

	t.Run("a page failing fails the list", func(t *testing.T) {
		r, gamma := setup(t)
		gamma.EXPECT().ListMarkets(mock.Anything, pm.MarketsQuery{Limit: 200}).Return(pm.Page[pm.Market]{Items: markets(0, 100), NextCursor: "c1"}, nil).Once()
		gamma.EXPECT().ListMarkets(mock.Anything, pm.MarketsQuery{Limit: 100, AfterCursor: "c1"}).Return(pm.Page[pm.Market]{}, errUpstream).Once()

		_, err := r.ListMarkets(ctx, ports.MarketFilter{Limit: 200})
		require.ErrorIs(t, err, errUpstream)
	})

	t.Run("no limit, the API's one page", func(t *testing.T) {
		r, gamma := setup(t)
		gamma.EXPECT().ListMarkets(mock.Anything, pm.MarketsQuery{}).Return(pm.Page[pm.Market]{Items: markets(0, 20), NextCursor: "c1"}, nil).Once()

		got, err := r.ListMarkets(ctx, ports.MarketFilter{})
		require.NoError(t, err)
		assert.Len(t, got.Items, 20)
	})
}

func tradesAt(cursor string, stamps ...int64) pm.Page[pm.Trade] {
	page := pm.Page[pm.Trade]{NextCursor: cursor}
	for _, ts := range stamps {
		page.Items = append(page.Items, pm.Trade{ConditionID: "0xc", TokenID: "t1", Timestamp: ts, TransactionHash: fmt.Sprint(ts)})
	}

	return page
}

func stampsOf(p ports.Page[domain.Trade]) []int64 {
	out := make([]int64, len(p.Items))
	for i, t := range p.Items {
		out[i] = t.At.Unix()
	}

	return out
}

// A market's trades come newest first over three years, whatever start and end say: the
// reader pages back to a window and keeps the trades inside it.
func TestReaderTradesWindow(t *testing.T) {
	ctx := context.Background()
	since := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	until := since.Add(time.Hour)
	s, u := since.Unix(), until.Unix()
	market := []domain.MarketID{"0xc"}

	query := func(limit int, cursor string) pm.TradesQuery {
		return pm.TradesQuery{Conditions: []string{"0xc"}, Limit: limit, Cursor: cursor}
	}

	setup := func(t *testing.T) (*Reader, *polymarketmocks.MockDataClient) {
		t.Helper()

		data := polymarketmocks.NewMockDataClient(t)

		return NewReader(polymarketmocks.NewMockGammaClient(t), polymarketmocks.NewMockClobClient(t), data), data
	}

	t.Run("paged back, the trades after until dropped, ending at the page past since", func(t *testing.T) {
		r, data := setup(t)
		data.EXPECT().Trades(mock.Anything, query(1000, "")).Return(tradesAt("c1", u+20, u+10, u, u-10), nil).Once()
		data.EXPECT().Trades(mock.Anything, query(1000, "c1")).Return(tradesAt("c2", u-20, s, s-1, s-10), nil).Once()

		got, err := r.Trades(ctx, ports.TradeFilter{MarketIDs: market, Since: since, Until: until, Limit: 50})
		require.NoError(t, err)
		assert.Equal(t, []int64{u, u - 10, u - 20, s}, stampsOf(got), "both ends count")
		assert.Empty(t, got.NextCursor, "the whole window")
	})

	t.Run("up to now, one page the size of the limit", func(t *testing.T) {
		r, data := setup(t)
		data.EXPECT().Trades(mock.Anything, query(2, "")).Return(tradesAt("c1", s+30, s+20), nil).Once()

		got, err := r.Trades(ctx, ports.TradeFilter{MarketIDs: market, Since: since, Limit: 2})
		require.NoError(t, err)
		assert.Equal(t, []int64{s + 30, s + 20}, stampsOf(got))
		assert.Equal(t, "c1", got.NextCursor, "more of the window may follow")
	})

	t.Run("up to now, stopping at the trades before since", func(t *testing.T) {
		r, data := setup(t)
		data.EXPECT().Trades(mock.Anything, query(50, "")).Return(tradesAt("c1", s+10, s-10, s-20), nil).Once()

		got, err := r.Trades(ctx, ports.TradeFilter{MarketIDs: market, Since: since, Limit: 50})
		require.NoError(t, err)
		assert.Equal(t, []int64{s + 10}, stampsOf(got))
		assert.Empty(t, got.NextCursor)
	})

	t.Run("the limit stops it inside a page, and its cursor goes on from there", func(t *testing.T) {
		r, data := setup(t)
		data.EXPECT().Trades(mock.Anything, query(1000, "")).Return(tradesAt("c1", u+10, u, u-10, u-20), nil).Twice()
		data.EXPECT().Trades(mock.Anything, query(1000, "c1")).Return(tradesAt("c2", u-30, s-1), nil).Once()

		f := ports.TradeFilter{MarketIDs: market, Since: since, Until: until, Limit: 2}

		first, err := r.Trades(ctx, f)
		require.NoError(t, err)
		assert.Equal(t, []int64{u, u - 10}, stampsOf(first))
		require.NotEmpty(t, first.NextCursor)

		f.Cursor = first.NextCursor

		second, err := r.Trades(ctx, f)
		require.NoError(t, err)
		assert.Equal(t, []int64{u - 20, u - 30}, stampsOf(second), "on from where the first stopped")
		assert.Empty(t, second.NextCursor)
	})

	t.Run("a wallet's window goes to the API as it is", func(t *testing.T) {
		r, data := setup(t)
		data.EXPECT().Trades(mock.Anything, pm.TradesQuery{User: "0xw", Conditions: []string{"0xc"}, Start: s, End: u, Limit: 10}).
			Return(tradesAt("", u+10, s-10), nil).Once()

		got, err := r.Trades(ctx, ports.TradeFilter{Wallet: "0xw", MarketIDs: market, Since: since, Until: until, Limit: 10})
		require.NoError(t, err)
		assert.Equal(t, []int64{u + 10, s - 10}, stampsOf(got), "the API's own bounds, not the reader's")
	})

	t.Run("a page failing fails the walk", func(t *testing.T) {
		r, data := setup(t)
		data.EXPECT().Trades(mock.Anything, query(1000, "")).Return(tradesAt("c1", u+10), nil).Once()
		data.EXPECT().Trades(mock.Anything, query(1000, "c1")).Return(pm.Page[pm.Trade]{}, errUpstream).Once()

		_, err := r.Trades(ctx, ports.TradeFilter{MarketIDs: market, Since: since, Until: until, Limit: 10})
		require.ErrorIs(t, err, errUpstream)
	})
}

// A window that starts too far back to reach is walked 50 pages, 50,000 trades, deep: the
// reader gives what it found in the window and a cursor where it stopped.
func TestReaderTradesWindowBound(t *testing.T) {
	until := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	u := until.Unix()

	data := polymarketmocks.NewMockDataClient(t)
	r := NewReader(polymarketmocks.NewMockGammaClient(t), polymarketmocks.NewMockClobClient(t), data)

	pages := 0

	data.EXPECT().Trades(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, q pm.TradesQuery) (pm.Page[pm.Trade], error) {
		assert.Equal(t, fmt.Sprintf("p%d", pages), cmp.Or(q.Cursor, "p0"))
		assert.Equal(t, 1000, q.Limit)
		assert.Zero(t, q.Start+q.End, "bounds the API ignores here")

		n := int64(pages)
		pages++

		next := fmt.Sprintf("p%d", pages)
		if pages == windowPages {
			return tradesAt(next, u, u-1), nil // the last page read reaches the window
		}

		return tradesAt(next, u+10_000-2*n, u+9_999-2*n), nil
	}).Times(windowPages)

	got, err := r.Trades(context.Background(), ports.TradeFilter{MarketIDs: []domain.MarketID{"0xc"}, Since: until.Add(-24 * time.Hour), Until: until, Limit: 100})
	require.NoError(t, err)
	assert.Equal(t, 50, pages)
	assert.Equal(t, []int64{u, u - 1}, stampsOf(got), "what it found")
	assert.Equal(t, "p50", got.NextCursor, "and that more is left")
}

func TestTradeCursor(t *testing.T) {
	for _, c := range []tradeCursor{{}, {api: "eyJh+/="}, {api: "eyJh+/=", skip: 3}, {skip: 2}} {
		assert.Equal(t, c, parseTradeCursor(c.String()), "%q", c.String())
	}

	assert.Equal(t, tradeCursor{api: "x~y"}, parseTradeCursor("x~y"), "a cursor that is not ours, as it is")
}

// The Data API serves at most 15 days from start to end: the reader reads a longer window
// a span at a time and joins them.
func TestReaderPriceHistoryWindow(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	const day = int64(24 * 60 * 60)

	point := func(ts int64, price string, res int) pm.PricePoint {
		return pm.PricePoint{Timestamp: ts, Price: dec(price), ResolutionSeconds: res}
	}

	// in is a point as the reader gives it, with the bucket Polymarket said it stands for.
	in := func(ts int64, price string, bucket time.Duration) domain.PricePoint {
		return domain.PricePoint{At: time.Unix(ts, 0).UTC(), Price: dec(price), Bucket: bucket}
	}

	// at is a point of a day's bucket, as most here are.
	at := func(ts int64, price string) domain.PricePoint { return in(ts, price, 24*time.Hour) }

	// settled is a market's settlement point, its history's last, marked so: it has no bucket.
	settled := func(ts int64, price string) domain.PricePoint {
		p := in(ts, price, 0)
		p.Settlement = true

		return p
	}

	query := func(start, end int64) pm.PriceHistoryQuery {
		return pm.PriceHistoryQuery{TokenID: "t1", Start: start, End: end, BucketSeconds: int(day)}
	}

	setup := func(t *testing.T) (*Reader, *polymarketmocks.MockDataClient) {
		t.Helper()

		data := polymarketmocks.NewMockDataClient(t)
		r := NewReader(polymarketmocks.NewMockGammaClient(t), polymarketmocks.NewMockClobClient(t), data)
		r.now = func() time.Time { return now }

		return r, data
	}

	t.Run("30 days in two spans of 15, joined in order and once each", func(t *testing.T) {
		r, data := setup(t)
		s, n := now.Unix()-30*day, now.Unix()
		m := s + 15*day

		data.EXPECT().PriceHistory(mock.Anything, query(s, m)).Return(pm.Page[pm.PricePoint]{Items: []pm.PricePoint{
			point(s, "0.40", 86400), point(s+day, "0.42", 86400),
			point(m, "0", 0), // the settlement the API ends any window with, the market resolving later
		}}, nil).Once()
		data.EXPECT().PriceHistory(mock.Anything, query(m, n)).
			Return(pm.Page[pm.PricePoint]{Items: []pm.PricePoint{point(m, "0.45", 86400), point(m+day, "0.5", 86400)}, NextCursor: "p2"}, nil).Once()

		second := query(m, n)
		second.Cursor = "p2"
		data.EXPECT().PriceHistory(mock.Anything, second).Return(pm.Page[pm.PricePoint]{Items: []pm.PricePoint{
			point(m+day, "0.5", 86400), point(m+2*day, "0.55", 86400),
			point(n-30, "0.98", 0), point(n-29, "1", 0), // its last tick, and its settlement
		}}, nil).Once()

		got, err := r.PriceHistory(ctx, ports.PriceHistoryFilter{TokenID: "t1", Since: now.Add(-30 * 24 * time.Hour), Bucket: 24 * time.Hour})
		require.NoError(t, err)
		assert.Equal(t, []domain.PricePoint{
			at(s, "0.40"), at(s+day, "0.42"), at(m, "0.45"), at(m+day, "0.5"), at(m+2*day, "0.55"), in(n-30, "0.98", 0), settled(n-29, "1"),
		}, got.Items)
		assert.Empty(t, got.NextCursor)
	})

	t.Run("a long window's spans meet and none passes 15 days", func(t *testing.T) {
		r, data := setup(t)
		since := now.Add(-40*24*time.Hour - time.Minute)

		var spans [][2]int64

		data.EXPECT().PriceHistory(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, q pm.PriceHistoryQuery) (pm.Page[pm.PricePoint], error) {
			spans = append(spans, [2]int64{q.Start, q.End})
			return pm.Page[pm.PricePoint]{Items: []pm.PricePoint{point(q.Start, "0.5", 86400)}}, nil
		}).Times(3)

		got, err := r.PriceHistory(ctx, ports.PriceHistoryFilter{TokenID: "t1", Since: since, Bucket: 24 * time.Hour})
		require.NoError(t, err)
		assert.Len(t, got.Items, 3)
		require.Len(t, spans, 3)
		assert.Equal(t, since.Unix(), spans[0][0])
		assert.Equal(t, now.Unix(), spans[2][1])

		for i, span := range spans {
			assert.LessOrEqual(t, span[1]-span[0], 15*day, "span %d", i)

			if i > 0 {
				assert.Equal(t, spans[i-1][1], span[0], "span %d starts where the one before ends", i)
			}
		}
	})

	t.Run("a settlement in an earlier span still ends the history", func(t *testing.T) {
		r, data := setup(t)
		s, n := now.Unix()-20*day, now.Unix()
		m := s + 15*day

		data.EXPECT().PriceHistory(mock.Anything, query(s, m)).Return(pm.Page[pm.PricePoint]{Items: []pm.PricePoint{
			point(s, "0.3", 86400), point(m-100, "0.01", 0), point(m-99, "0", 0),
		}}, nil).Once()
		data.EXPECT().PriceHistory(mock.Anything, query(m, n)).Return(pm.Page[pm.PricePoint]{}, nil).Once()

		got, err := r.PriceHistory(ctx, ports.PriceHistoryFilter{TokenID: "t1", Since: time.Unix(s, 0), Bucket: 24 * time.Hour})
		require.NoError(t, err)
		assert.Equal(t, []domain.PricePoint{at(s, "0.3"), in(m-100, "0.01", 0), settled(m-99, "0")}, got.Items)
	})

	t.Run("a window with an end keeps nothing from it on", func(t *testing.T) {
		r, data := setup(t)
		s, e := now.Unix()-20*day, now.Unix()-2*day
		m := s + 15*day

		data.EXPECT().PriceHistory(mock.Anything, query(s, m)).
			Return(pm.Page[pm.PricePoint]{Items: []pm.PricePoint{point(s, "0.3", 86400), point(m, "0", 0)}}, nil).Once()
		data.EXPECT().PriceHistory(mock.Anything, query(m, e)).
			Return(pm.Page[pm.PricePoint]{Items: []pm.PricePoint{point(m, "0.35", 86400), point(e, "0", 0)}}, nil).Once()

		got, err := r.PriceHistory(ctx, ports.PriceHistoryFilter{TokenID: "t1", Since: time.Unix(s, 0), Until: time.Unix(e, 0), Bucket: 24 * time.Hour})
		require.NoError(t, err)
		assert.Equal(t, []domain.PricePoint{at(s, "0.3"), at(m, "0.35")}, got.Items, "a settlement placed at the end is not in the window")
	})

	t.Run("the limit stops it, and its cursor goes on after the last point", func(t *testing.T) {
		r, data := setup(t)
		s, n := now.Unix()-20*day, now.Unix()
		m := s + 15*day

		first := query(s, m)
		first.Limit = 3
		data.EXPECT().PriceHistory(mock.Anything, first).Return(pm.Page[pm.PricePoint]{Items: []pm.PricePoint{
			point(s, "0.1", 86400), point(s+day, "0.2", 86400), point(s+2*day, "0.3", 86400),
		}, NextCursor: "p2"}, nil).Once()

		f := ports.PriceHistoryFilter{TokenID: "t1", Since: time.Unix(s, 0), Bucket: 24 * time.Hour, Limit: 3}

		got, err := r.PriceHistory(ctx, f)
		require.NoError(t, err)
		assert.Equal(t, []domain.PricePoint{at(s, "0.1"), at(s+day, "0.2"), at(s+2*day, "0.3")}, got.Items)
		require.NotEmpty(t, got.NextCursor)

		on := s + 2*day + 1
		resumed := query(on, on+15*day)
		resumed.Limit = 3
		data.EXPECT().PriceHistory(mock.Anything, resumed).
			Return(pm.Page[pm.PricePoint]{Items: []pm.PricePoint{point(s+3*day, "0.4", 86400), point(s+4*day, "0.5", 86400)}}, nil).Once()

		last := query(on+15*day, n)
		last.Limit = 1
		data.EXPECT().PriceHistory(mock.Anything, last).
			Return(pm.Page[pm.PricePoint]{Items: []pm.PricePoint{point(n-day, "0.6", 86400)}}, nil).Once()

		f.Cursor = got.NextCursor

		got, err = r.PriceHistory(ctx, f)
		require.NoError(t, err)
		assert.Equal(t, []domain.PricePoint{at(s+3*day, "0.4"), at(s+4*day, "0.5"), at(n-day, "0.6")}, got.Items)
		assert.Empty(t, got.NextCursor)
	})

	t.Run("a long window at coarse buckets read from the whole history", func(t *testing.T) {
		r, data := setup(t)
		s, e := now.Unix()-90*day, now.Unix()-10*day

		whole := pm.PriceHistoryQuery{TokenID: "t1", Interval: "max", BucketSeconds: int(day)}
		data.EXPECT().PriceHistory(mock.Anything, whole).Return(pm.Page[pm.PricePoint]{Items: []pm.PricePoint{
			point(s-day, "0.1", 86400), point(s, "0.2", 86400),
		}, NextCursor: "p2"}, nil).Once()

		whole.Cursor = "p2"
		data.EXPECT().PriceHistory(mock.Anything, whole).Return(pm.Page[pm.PricePoint]{Items: []pm.PricePoint{
			point(e-day, "0.3", 86400), point(e, "0.4", 86400), point(now.Unix()-5, "1", 0),
		}}, nil).Once()

		got, err := r.PriceHistory(ctx, ports.PriceHistoryFilter{TokenID: "t1", Since: time.Unix(s, 0), Until: time.Unix(e, 0), Bucket: 24 * time.Hour, Limit: 10})
		require.NoError(t, err)
		assert.Equal(t, []domain.PricePoint{at(s, "0.2"), at(e-day, "0.3")}, got.Items, "only the window")
		assert.Empty(t, got.NextCursor)
	})

	t.Run("a window from before the history begins starts where it does", func(t *testing.T) {
		r, data := setup(t)
		begin := historyStart.Unix()
		e := begin + 20*day

		hourly := func(start, end int64) pm.PriceHistoryQuery {
			return pm.PriceHistoryQuery{TokenID: "t1", Start: start, End: end, BucketSeconds: 3600}
		}

		data.EXPECT().PriceHistory(mock.Anything, hourly(begin, begin+15*day)).
			Return(pm.Page[pm.PricePoint]{Items: []pm.PricePoint{point(begin, "0.5", 3600)}}, nil).Once()
		data.EXPECT().PriceHistory(mock.Anything, hourly(begin+15*day, e)).Return(pm.Page[pm.PricePoint]{}, nil).Once()

		got, err := r.PriceHistory(ctx, ports.PriceHistoryFilter{
			TokenID: "t1", Since: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), Until: time.Unix(e, 0), Bucket: time.Hour,
		})
		require.NoError(t, err)
		assert.Equal(t, []domain.PricePoint{in(begin, "0.5", time.Hour)}, got.Items)
	})

	t.Run("a cursor that is not a time", func(t *testing.T) {
		r, _ := setup(t)

		_, err := r.PriceHistory(ctx, ports.PriceHistoryFilter{TokenID: "t1", Since: now.Add(-time.Hour), Cursor: "abc"})
		require.ErrorIs(t, err, domain.ErrInvalidInput)
	})
}

// The trade archive pages back through a market's trades, the most a request gives at a
// time; a cursor the Data API refuses is a stale one, to start over without.
func TestReaderMarketTradePage(t *testing.T) {
	ctx := context.Background()
	query := func(cursor string) pm.TradesQuery {
		return pm.TradesQuery{Conditions: []string{"0xc"}, Limit: 1000, Cursor: cursor}
	}

	setup := func(t *testing.T) (*Reader, *polymarketmocks.MockDataClient) {
		t.Helper()

		data := polymarketmocks.NewMockDataClient(t)

		return NewReader(polymarketmocks.NewMockGammaClient(t), polymarketmocks.NewMockClobClient(t), data), data
	}

	t.Run("a page and where the next starts", func(t *testing.T) {
		r, data := setup(t)
		data.EXPECT().Trades(mock.Anything, query("")).Return(tradesAt("c1", 30, 20), nil).Once()
		data.EXPECT().Trades(mock.Anything, query("c1")).Return(tradesAt("", 10), nil).Once()

		page, err := r.MarketTradePage(ctx, "0xc", "")
		require.NoError(t, err)
		assert.Equal(t, "c1", page.Next)
		require.Len(t, page.Trades, 2)
		assert.Equal(t, time.Unix(30, 0).UTC(), page.Trades[0].At)

		page, err = r.MarketTradePage(ctx, "0xc", "c1")
		require.NoError(t, err)
		assert.Empty(t, page.Next, "the market's first trade")
	})

	t.Run("a cursor refused is stale", func(t *testing.T) {
		r, data := setup(t)
		data.EXPECT().Trades(mock.Anything, query("old")).Return(pm.Page[pm.Trade]{}, &pm.APIError{StatusCode: 400, Body: `{"error":"invalid cursor"}`}).Once()

		_, err := r.MarketTradePage(ctx, "0xc", "old")
		require.ErrorIs(t, err, ports.ErrStaleCursor)
	})

	t.Run("other failures are themselves", func(t *testing.T) {
		r, data := setup(t)
		data.EXPECT().Trades(mock.Anything, query("")).Return(pm.Page[pm.Trade]{}, &pm.APIError{StatusCode: 400}).Once()
		data.EXPECT().Trades(mock.Anything, query("c1")).Return(pm.Page[pm.Trade]{}, errUpstream).Once()

		_, err := r.MarketTradePage(ctx, "0xc", "")
		require.Error(t, err)
		assert.NotErrorIs(t, err, ports.ErrStaleCursor, "no cursor to be stale")

		_, err = r.MarketTradePage(ctx, "0xc", "c1")
		require.ErrorIs(t, err, errUpstream)
		assert.NotErrorIs(t, err, ports.ErrStaleCursor)
	})
}
