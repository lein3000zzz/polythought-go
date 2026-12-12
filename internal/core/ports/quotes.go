package ports

import (
	"context"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// QuoteRepository keeps the best bid and ask recorded for outcome tokens: a row a token a
// minute at most, the latest quote of that minute, and one an hour at least while it is
// recorded. A minute without a row saw no change, so the quote before it still held; an
// hour without one, the token was not being recorded.
type QuoteRepository interface {
	// SaveQuotes keeps each quote as its token's for the minute it falls in, in place of
	// an earlier one of that minute.
	SaveQuotes(ctx context.Context, quotes []domain.Quote) error
	// Quotes are a token's quotes recorded from from to to, both included, the oldest first.
	Quotes(ctx context.Context, token domain.TokenID, from, to time.Time) ([]domain.Quote, error)
	// QuoteAt is a token's last quote recorded at or before at: what held then, to the
	// minute, as only each minute's last quote is kept. domain.ErrNotFound if there is none.
	QuoteAt(ctx context.Context, token domain.TokenID, at time.Time) (domain.Quote, error)
	// SweepQuotes drops the quotes of the minutes before then, and says how many it dropped.
	SweepQuotes(ctx context.Context, before time.Time) (int64, error)
}

// OrderedTokens says which outcome tokens workflows placed orders on since then, each with
// when its latest order was placed. Settlements are no orders.
type OrderedTokens interface {
	TokensOrdered(ctx context.Context, since time.Time) (map[domain.TokenID]time.Time, error)
}
