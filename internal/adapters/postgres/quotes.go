package postgres

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

var _ ports.QuoteRepository = (*Quotes)(nil)

// quotesPerInsert keeps one insert's parameters well under what Postgres takes.
const quotesPerInsert = 1000

// Quotes keeps the best bid and ask recorded for outcome tokens, each token's ID once in
// quote_tokens and its quotes by the number it has there.
type Quotes struct {
	db *DB
}

func NewQuotes(db *DB) *Quotes {
	return &Quotes{db: db}
}

func (r *Quotes) SaveQuotes(ctx context.Context, quotes []domain.Quote) error {
	if len(quotes) == 0 {
		return nil
	}

	// One a token a minute, as an insert may not change a row twice: the later.
	type key struct {
		token  domain.TokenID
		minute time.Time
	}

	latest := make(map[key]domain.Quote, len(quotes))

	for _, q := range quotes {
		k := key{q.TokenID, q.At.UTC().Truncate(time.Minute)}
		if was, ok := latest[k]; !ok || !q.At.Before(was.At) {
			latest[k] = q
		}
	}

	rows := make([]domain.Quote, 0, len(latest))
	tokens := make([]string, 0, len(latest))

	for _, q := range latest {
		rows = append(rows, q)
		tokens = append(tokens, string(q.TokenID))
	}

	slices.Sort(tokens)
	tokens = slices.Compact(tokens)

	return r.db.WithinTx(ctx, func(ctx context.Context) error {
		ids, err := r.tokenIDs(ctx, tokens)
		if err != nil {
			return err
		}

		for part := range slices.Chunk(rows, quotesPerInsert) {
			if err := r.insert(ctx, part, ids); err != nil {
				return err
			}
		}

		return nil
	})
}

// tokenIDs are the numbers of tokens, each given one the first time it is seen.
func (r *Quotes) tokenIDs(ctx context.Context, tokens []string) (map[domain.TokenID]int64, error) {
	// Only the new ones are inserted: one conflicting would use up a number all the same.
	_, err := r.db.conn(ctx).ExecContext(ctx, `
		INSERT INTO quote_tokens (token_id)
		SELECT t FROM unnest($1::text[]) t
		WHERE NOT EXISTS (SELECT 1 FROM quote_tokens q WHERE q.token_id = t)
		ON CONFLICT (token_id) DO NOTHING`, tokens)
	if err != nil {
		return nil, err
	}

	rows, err := r.db.conn(ctx).QueryContext(ctx, `SELECT id, token_id FROM quote_tokens WHERE token_id = ANY($1::text[])`, tokens)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	ids := make(map[domain.TokenID]int64, len(tokens))

	for rows.Next() {
		var (
			id    int64
			token string
		)

		if err := rows.Scan(&id, &token); err != nil {
			return nil, err
		}

		ids[domain.TokenID(token)] = id
	}

	return ids, rows.Err()
}

func (r *Quotes) insert(ctx context.Context, quotes []domain.Quote, ids map[domain.TokenID]int64) error {
	const columns = 7

	var sb strings.Builder

	sb.WriteString(`INSERT INTO market_quotes AS q (token, minute, at, bid, bid_size, ask, ask_size) VALUES `)

	args := make([]any, 0, len(quotes)*columns)

	for i, q := range quotes {
		id, ok := ids[q.TokenID]
		if !ok {
			return fmt.Errorf("postgres: quote token %s has no number", q.TokenID)
		}

		if i > 0 {
			sb.WriteString(", ")
		}

		n := i * columns
		fmt.Fprintf(&sb, "($%d::bigint, $%d::timestamptz, $%d::timestamptz, $%d::numeric, $%d::numeric, $%d::numeric, $%d::numeric)",
			n+1, n+2, n+3, n+4, n+5, n+6, n+7)

		at := q.At.UTC()
		args = append(args, id, at.Truncate(time.Minute), at,
			orNull(q.Bid.Price), orNull(q.Bid.Size), orNull(q.Ask.Price), orNull(q.Ask.Size))
	}

	// A quote of the minute already kept replaces it if it is no older.
	sb.WriteString(` ON CONFLICT (token, minute) DO UPDATE SET
		at = EXCLUDED.at, bid = EXCLUDED.bid, bid_size = EXCLUDED.bid_size, ask = EXCLUDED.ask, ask_size = EXCLUDED.ask_size
		WHERE q.at <= EXCLUDED.at`)

	_, err := r.db.conn(ctx).ExecContext(ctx, sb.String(), args...)

	return err
}

// orNull is a price or size as the table keeps it: NULL for zero, none.
func orNull(d decimal.Decimal) any {
	if d.IsZero() {
		return nil
	}

	return d.String()
}

const quoteColumns = `
	SELECT q.at, q.bid, q.bid_size, q.ask, q.ask_size
	FROM market_quotes q JOIN quote_tokens t ON t.id = q.token`

func (r *Quotes) Quotes(ctx context.Context, token domain.TokenID, from, to time.Time) ([]domain.Quote, error) {
	from, to = from.UTC(), to.UTC()

	rows, err := r.db.conn(ctx).QueryContext(ctx, quoteColumns+`
		WHERE t.token_id = $1 AND q.minute >= $2 AND q.minute <= $3 AND q.at >= $4 AND q.at <= $3
		ORDER BY q.minute`, string(token), from.Truncate(time.Minute), to, from)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []domain.Quote

	for rows.Next() {
		q, err := scanQuote(rows, token)
		if err != nil {
			return nil, err
		}

		out = append(out, q)
	}

	return out, rows.Err()
}

func (r *Quotes) QuoteAt(ctx context.Context, token domain.TokenID, at time.Time) (domain.Quote, error) {
	at = at.UTC()

	rows, err := r.db.conn(ctx).QueryContext(ctx, quoteColumns+`
		WHERE t.token_id = $1 AND q.minute <= $2 AND q.at <= $2
		ORDER BY q.minute DESC LIMIT 1`, string(token), at)
	if err != nil {
		return domain.Quote{}, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return domain.Quote{}, err
		}

		return domain.Quote{}, domain.ErrNotFound
	}

	return scanQuote(rows, token)
}

func scanQuote(row interface{ Scan(...any) error }, token domain.TokenID) (domain.Quote, error) {
	var (
		at                         time.Time
		bid, bidSize, ask, askSize decimal.NullDecimal
	)

	if err := row.Scan(&at, &bid, &bidSize, &ask, &askSize); err != nil {
		return domain.Quote{}, err
	}

	return domain.Quote{
		TokenID: token,
		At:      at.UTC(),
		Bid:     domain.Level{Price: bid.Decimal, Size: bidSize.Decimal},
		Ask:     domain.Level{Price: ask.Decimal, Size: askSize.Decimal},
	}, nil
}

// SweepQuotes drops the quotes of the minutes before then, and then the tokens left with
// none.
func (r *Quotes) SweepQuotes(ctx context.Context, before time.Time) (int64, error) {
	res, err := r.db.conn(ctx).ExecContext(ctx, `DELETE FROM market_quotes WHERE minute < $1`, before.UTC())
	if err != nil {
		return 0, err
	}

	dropped, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}

	// A token given its number by a save not yet committed has no quote yet, but its quote
	// keeps it as the save commits, failing this: the tokens left go in a later sweep.
	_, err = r.db.conn(ctx).ExecContext(ctx, `
		DELETE FROM quote_tokens t WHERE NOT EXISTS (SELECT 1 FROM market_quotes q WHERE q.token = t.id)`)
	if err != nil && !isForeignKeyViolation(err) {
		return dropped, err
	}

	return dropped, nil
}
