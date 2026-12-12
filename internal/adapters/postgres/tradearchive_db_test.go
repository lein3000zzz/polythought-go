//go:build db

package postgres_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/postgres"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// Token IDs and a market as Polymarket has them.
const (
	archiveMarket = domain.MarketID("0x5db999fad322cea2914535aae5517060c3f80ad6d8c0231cde2124a434d16846")
	archiveYes    = domain.TokenID("71321045679252212594626385532706912750332728571942532289631379312455583992563")
	archiveNo     = domain.TokenID("52114319501245915516055106046884209969926127482827954674443846427813813222426")
)

func archiveTrade(market domain.MarketID, when time.Time, i, n int) ports.ArchiveTrade {
	t := domain.Trade{
		MarketID: market, TokenID: archiveYes, Outcome: "Yes", Side: domain.SideBuy,
		Price: num("0.3099999994"), Size: num("61.935484"),
		Wallet: domain.WalletAddress(fmt.Sprintf("0x%040x", 0xeebde7a0+i)), At: when,
		TxHash: fmt.Sprintf("0x%064x", 0x1a0ef6d6+i), Title: "Will it rain?", Slug: "rain", EventSlug: "weather",
	}

	if i%2 == 1 {
		t.TokenID, t.Outcome, t.Side = archiveNo, "No", domain.SideSell
	}

	return ports.ArchiveTrade{Trade: t, N: n}
}

func TestTradeArchive(t *testing.T) {
	ctx := context.Background()

	db := fresh(t)
	repo := postgres.NewTradeArchive(db)

	sec := func(s int) time.Time { return at.Add(time.Duration(s) * time.Second) }

	t.Run("keeps each trade once, with its market and tokens", func(t *testing.T) {
		page := []ports.ArchiveTrade{
			archiveTrade(archiveMarket, sec(30), 3, 0), archiveTrade(archiveMarket, sec(20), 2, 0),
			archiveTrade(archiveMarket, sec(20), 2, 1), // the same transaction's second trade
			archiveTrade(archiveMarket, sec(10), 1, 0),
		}
		span := ports.ArchiveSpan{Since: sec(11), Until: sec(40), Cursor: "c1"}

		id, added, err := repo.SaveFill(ctx, ports.ArchiveFill{Market: archiveMarket, Trades: page, Span: &span})
		require.NoError(t, err)
		assert.EqualValues(t, 4, added)
		assert.NotZero(t, id)

		// Read again, as by a later fill: none new.
		span.ID, span.Since, span.Cursor = id, sec(1), "c2"
		again, added, err := repo.SaveFill(ctx, ports.ArchiveFill{Market: archiveMarket, Trades: page[1:], Span: &span})
		require.NoError(t, err)
		assert.Zero(t, added)
		assert.Equal(t, id, again, "the span kept in place")

		spans, err := repo.Spans(ctx, archiveMarket)
		require.NoError(t, err)
		assert.Equal(t, []ports.ArchiveSpan{{ID: id, Since: sec(1), Until: sec(40), Cursor: "c2"}}, spans)

		got, next, err := repo.Trades(ctx, archiveMarket, sec(0), sec(60), "", 10)
		require.NoError(t, err)
		assert.Empty(t, next)
		require.Len(t, got, 4)

		want := page[3].Trade
		assert.Equal(t, want, got[0], "every field back as it went in")
		assert.Equal(t, "0.3099999994", got[0].Price.String())
		assert.Equal(t, sec(30), got[3].At, "the oldest first")
		assert.Equal(t, domain.SideSell, got[3].Side)
		assert.Equal(t, archiveNo, got[3].TokenID)

		u, err := repo.Usage(ctx)
		require.NoError(t, err)
		assert.EqualValues(t, 1, u.Markets)
		assert.EqualValues(t, 4, u.Trades)
		assert.EqualValues(t, 4*postgres.ArchiveTradeBytes, u.Bytes)
		assert.Positive(t, u.Disk)
	})

	t.Run("pages oldest first, and refuses a cursor of no page", func(t *testing.T) {
		var all []domain.Trade

		cursor := ""

		for range 5 {
			got, next, err := repo.Trades(ctx, archiveMarket, sec(0), sec(60), cursor, 3)
			require.NoError(t, err)

			all = append(all, got...)
			if cursor = next; cursor == "" {
				break
			}
		}

		require.Len(t, all, 4)
		assert.Equal(t, sec(10), all[0].At)
		assert.Equal(t, sec(30), all[3].At)

		within, _, err := repo.Trades(ctx, archiveMarket, sec(20), sec(20), "", 10)
		require.NoError(t, err)
		assert.Len(t, within, 2, "both ends count")

		_, _, err = repo.Trades(ctx, archiveMarket, sec(0), sec(60), "nope", 3)
		require.ErrorIs(t, err, domain.ErrInvalidInput)
	})

	t.Run("spans taken in go, and one swept away is kept anew", func(t *testing.T) {
		const market = domain.MarketID("0xspans")

		lower := ports.ArchiveSpan{Since: sec(0), Until: sec(9), First: true}
		low, _, err := repo.SaveFill(ctx, ports.ArchiveFill{Market: market, Span: &lower})
		require.NoError(t, err)

		upper := ports.ArchiveSpan{Since: sec(20), Until: sec(29), Cursor: "c"}
		up, _, err := repo.SaveFill(ctx, ports.ArchiveFill{Market: market, Span: &upper})
		require.NoError(t, err)

		merged := ports.ArchiveSpan{ID: up, Since: sec(0), Until: sec(29), First: true}
		id, _, err := repo.SaveFill(ctx, ports.ArchiveFill{Market: market, Span: &merged, Merged: []int64{low}})
		require.NoError(t, err)
		assert.Equal(t, up, id)

		spans, err := repo.Spans(ctx, market)
		require.NoError(t, err)
		require.Len(t, spans, 1)
		assert.Equal(t, sec(0), spans[0].Since)
		assert.True(t, spans[0].First)

		gone := ports.ArchiveSpan{ID: low, Since: sec(30), Until: sec(39)}
		id, _, err = repo.SaveFill(ctx, ports.ArchiveFill{Market: market, Span: &gone})
		require.NoError(t, err)
		assert.NotEqual(t, low, id)
	})

	t.Run("evicts the market read longest ago, whole, but those spared", func(t *testing.T) {
		const other = domain.MarketID("0xother")

		_, _, err := repo.SaveFill(ctx, ports.ArchiveFill{Market: other, Trades: []ports.ArchiveTrade{archiveTrade(other, sec(5), 9, 0)}})
		require.NoError(t, err)

		future := time.Now().Add(time.Hour)
		require.NoError(t, repo.Touch(ctx, archiveMarket, future))
		require.NoError(t, repo.Touch(ctx, "0xspans", future))

		market, trades, ok, err := repo.EvictLeastRead(ctx, []domain.MarketID{"0xspans"})
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, other, market)
		assert.EqualValues(t, 1, trades)

		market, _, ok, err = repo.EvictLeastRead(ctx, []domain.MarketID{"0xspans"})
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, archiveMarket, market)

		got, _, err := repo.Trades(ctx, archiveMarket, sec(0), sec(60), "", 10)
		require.NoError(t, err)
		assert.Empty(t, got, "its trades went with it")

		var tokens int
		require.NoError(t, db.Pool.QueryRow(ctx, `SELECT count(*) FROM archive_tokens`).Scan(&tokens))
		assert.Zero(t, tokens, "and its tokens")

		_, _, ok, err = repo.EvictLeastRead(ctx, []domain.MarketID{"0xspans"})
		require.NoError(t, err)
		assert.False(t, ok, "none left to evict")
	})

	t.Run("sweeps the trades from before then, and the spans' parts", func(t *testing.T) {
		db := fresh(t)
		repo := postgres.NewTradeArchive(db)

		var page []ports.ArchiveTrade
		for i := range 10 {
			page = append(page, archiveTrade(archiveMarket, sec(i*10), i, 0))
		}

		span := ports.ArchiveSpan{Since: sec(0), Until: sec(95), First: true}
		_, _, err := repo.SaveFill(ctx, ports.ArchiveFill{Market: archiveMarket, Trades: page, Span: &span})
		require.NoError(t, err)

		old := ports.ArchiveSpan{Since: sec(-100), Until: sec(-50)}
		_, _, err = repo.SaveFill(ctx, ports.ArchiveFill{Market: archiveMarket, Span: &old})
		require.NoError(t, err)

		dropped, err := repo.Sweep(ctx, sec(45))
		require.NoError(t, err)
		assert.EqualValues(t, 5, dropped)

		spans, err := repo.Spans(ctx, archiveMarket)
		require.NoError(t, err)
		require.Len(t, spans, 1, "the span wholly before went")
		assert.Equal(t, sec(45), spans[0].Since)
		assert.False(t, spans[0].First, "its first trade is gone")

		u, err := repo.Usage(ctx)
		require.NoError(t, err)
		assert.EqualValues(t, 5, u.Trades)
	})
}

// TestTradeArchiveSize measures what a trade takes, its row and its key's entry, kept as a
// fill keeps them, which the storage cap counts as postgres.ArchiveTradeBytes.
func TestTradeArchiveSize(t *testing.T) {
	ctx := context.Background()

	db := fresh(t)
	repo := postgres.NewTradeArchive(db)

	const n = 50_000

	page := make([]ports.ArchiveTrade, 0, 1000)

	// Newest first, as a fill reads them.
	for i := range n {
		page = append(page, archiveTrade(archiveMarket, at.Add(-time.Duration(i)*7*time.Second), i, 0))

		if len(page) == cap(page) {
			_, _, err := repo.SaveFill(ctx, ports.ArchiveFill{Market: archiveMarket, Trades: page})
			require.NoError(t, err)

			page = page[:0]
		}
	}

	_, err := db.Pool.Exec(ctx, `VACUUM ANALYZE archive_trades`)
	require.NoError(t, err)

	var bytes int64
	require.NoError(t, db.Pool.QueryRow(ctx, `SELECT pg_total_relation_size('archive_trades')`).Scan(&bytes))

	per := bytes / n
	t.Logf("a trade takes %d bytes: %d for %d trades", per, bytes, n)
	assert.InDelta(t, postgres.ArchiveTradeBytes, per, 40, "ArchiveTradeBytes is off")
}
