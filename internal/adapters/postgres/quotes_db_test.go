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
)

func TestQuotes(t *testing.T) {
	ctx := context.Background()

	db := fresh(t)
	repo := postgres.NewQuotes(db)

	// Token IDs as Polymarket has them: some 78 digits.
	const (
		yes = domain.TokenID("71321045679252212594626385532706912750332728571942532289631379312455583992563")
		no  = domain.TokenID("52114319501245915516055106046884209969926127482827954674443846427813813222426")
	)

	minute := func(m, s int) time.Time { return at.Add(time.Duration(m)*time.Minute + time.Duration(s)*time.Second) }

	quote := func(token domain.TokenID, when time.Time, bid, bidSize, ask, askSize string) domain.Quote {
		q := domain.Quote{TokenID: token, At: when}
		if bid != "" {
			q.Bid = domain.Level{Price: num(bid)}
		}

		if bidSize != "" {
			q.Bid.Size = num(bidSize)
		}

		if ask != "" {
			q.Ask = domain.Level{Price: num(ask)}
		}

		if askSize != "" {
			q.Ask.Size = num(askSize)
		}

		return q
	}

	assertQuote := func(t *testing.T, want, got domain.Quote) {
		t.Helper()

		assert.Equal(t, want.TokenID, got.TokenID)
		assert.Equal(t, want.At, got.At)
		assert.Equal(t, want.Bid.Price.String(), got.Bid.Price.String(), "bid")
		assert.Equal(t, want.Bid.Size.String(), got.Bid.Size.String(), "bid size")
		assert.Equal(t, want.Ask.Price.String(), got.Ask.Price.String(), "ask")
		assert.Equal(t, want.Ask.Size.String(), got.Ask.Size.String(), "ask size")
	}

	q0 := quote(yes, minute(0, 15), "0.123", "1234.567891", "0.987", "0.000001")
	q1 := quote(yes, minute(1, 50), "0.124", "", "", "") // the size not said, no asks
	q5 := quote(yes, minute(5, 0), "0.2", "10", "0.3", "20")
	n2 := quote(no, minute(2, 0), "0.7", "1", "0.8", "2")

	t.Run("saves quotes, decimals exact, a side with none as none", func(t *testing.T) {
		require.NoError(t, repo.SaveQuotes(ctx, nil))
		require.NoError(t, repo.SaveQuotes(ctx, []domain.Quote{q0, n2}))
		require.NoError(t, repo.SaveQuotes(ctx, []domain.Quote{q1, q5}))

		got, err := repo.Quotes(ctx, yes, at, minute(10, 0))
		require.NoError(t, err)
		require.Len(t, got, 3)
		assertQuote(t, q0, got[0])
		assertQuote(t, q1, got[1])
		assertQuote(t, q5, got[2])

		assert.Equal(t, 2, count(t, db, "quote_tokens"), "each token kept once")
	})

	t.Run("a minute keeps its last quote, one row", func(t *testing.T) {
		later := quote(yes, minute(0, 40), "0.125", "3", "0.9", "4")
		earlier := quote(yes, minute(0, 5), "0.5", "3", "0.6", "4")

		require.NoError(t, repo.SaveQuotes(ctx, []domain.Quote{later}))
		require.NoError(t, repo.SaveQuotes(ctx, []domain.Quote{earlier}))

		got, err := repo.Quotes(ctx, yes, minute(0, 0), minute(0, 59))
		require.NoError(t, err)
		require.Len(t, got, 1)
		assertQuote(t, later, got[0])

		// In one batch too.
		again := quote(yes, minute(0, 45), "0.126", "", "0.9", "")
		require.NoError(t, repo.SaveQuotes(ctx, []domain.Quote{again, earlier}))

		got, err = repo.Quotes(ctx, yes, minute(0, 0), minute(0, 59))
		require.NoError(t, err)
		require.Len(t, got, 1)
		assertQuote(t, again, got[0])

		q0 = again
	})

	t.Run("reads quotes between two times", func(t *testing.T) {
		got, err := repo.Quotes(ctx, yes, minute(0, 50), minute(5, 0))
		require.NoError(t, err)
		require.Len(t, got, 2, "the first minute's quote came before from")
		assertQuote(t, q1, got[0])
		assertQuote(t, q5, got[1])

		got, err = repo.Quotes(ctx, "unknown", at, minute(10, 0))
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("reads the last quote at or before a time", func(t *testing.T) {
		tests := []struct {
			name string
			at   time.Time
			want domain.Quote
		}{
			{"at a quote", minute(1, 50), q1},
			{"carried on while it did not change", minute(4, 59), q1},
			{"in its minute, before its quote", minute(5, 0).Add(-time.Nanosecond), q1},
			{"long after", minute(600, 0), q5},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				got, err := repo.QuoteAt(ctx, yes, tt.at)
				require.NoError(t, err)
				assertQuote(t, tt.want, got)
			})
		}

		_, err := repo.QuoteAt(ctx, yes, minute(0, 44))
		require.ErrorIs(t, err, domain.ErrNotFound, "before the first quote")

		_, err = repo.QuoteAt(ctx, "unknown", minute(10, 0))
		require.ErrorIs(t, err, domain.ErrNotFound)
	})

	t.Run("sweeps the minutes before a time, then the tokens left with none", func(t *testing.T) {
		dropped, err := repo.SweepQuotes(ctx, minute(2, 0))
		require.NoError(t, err)
		assert.EqualValues(t, 2, dropped, "yes's first two minutes; no's minute 2 is not before")

		got, err := repo.Quotes(ctx, yes, at, minute(10, 0))
		require.NoError(t, err)
		require.Len(t, got, 1)
		assertQuote(t, q5, got[0])
		assert.Equal(t, 2, count(t, db, "quote_tokens"))

		dropped, err = repo.SweepQuotes(ctx, minute(3, 0))
		require.NoError(t, err)
		assert.EqualValues(t, 1, dropped)
		assert.Equal(t, 1, count(t, db, "quote_tokens"), "no has no quotes left")

		// A token swept away is given a number again when next recorded.
		require.NoError(t, repo.SaveQuotes(ctx, []domain.Quote{n2}))

		got, err = repo.Quotes(ctx, no, at, minute(10, 0))
		require.NoError(t, err)
		require.Len(t, got, 1)
		assertQuote(t, n2, got[0])
	})
}

func TestTokensOrdered(t *testing.T) {
	ctx := context.Background()

	db := fresh(t)
	ledger := postgres.NewLedger(db)
	alice := seedUser(t, db, "alice@example.com", domain.RoleUser)

	w := newWorkflow(alice.ID, "trades")
	require.NoError(t, postgres.NewWorkflows(db).Create(ctx, w))

	order := func(token domain.TokenID, typ domain.OrderType, status domain.OrderStatus, when time.Time) {
		t.Helper()

		require.NoError(t, ledger.Record(ctx, domain.PlacedOrder{
			OrderRequest: domain.OrderRequest{
				WorkflowID: w.ID, OwnerID: alice.ID, NodeID: "buy", Mode: domain.ModePaper,
				TokenID: token, MarketID: "0xm", Side: domain.SideBuy, Type: typ, Price: num("0.5"), Dollars: num("1"),
			},
			ID: domain.OrderID(newID()), Status: status, CreatedAt: when,
		}, nil))
	}

	order("t-old", domain.OrderFAK, domain.OrderUnfilled, at.Add(-8*24*time.Hour))
	order("t-yes", domain.OrderFAK, domain.OrderUnfilled, at.Add(-2*time.Hour))
	order("t-yes", domain.OrderGTC, domain.OrderRefused, at.Add(-time.Hour))
	order("t-no", domain.OrderFOK, domain.OrderUnfilled, at.Add(-3*time.Hour))
	order("t-settled", domain.OrderSettle, domain.OrderUnfilled, at.Add(-time.Hour))

	got, err := ledger.TokensOrdered(ctx, at.Add(-7*24*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, map[domain.TokenID]time.Time{
		"t-yes": at.Add(-time.Hour),
		"t-no":  at.Add(-3 * time.Hour),
	}, got)
}

// count is how many rows a table has.
func count(t *testing.T, db *postgres.DB, table string) int {
	t.Helper()

	var n int
	require.NoError(t, db.Pool.QueryRow(context.Background(), fmt.Sprintf(`SELECT count(*) FROM %s`, table)).Scan(&n))

	return n
}
