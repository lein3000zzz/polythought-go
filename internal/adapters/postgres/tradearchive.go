package postgres

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

var _ ports.TradeArchiveRepository = (*TradeArchive)(nil)

const (
	// archiveTradesPerInsert keeps one insert's parameters well under what Postgres takes.
	archiveTradesPerInsert = 1000

	// ArchiveTradeBytes is what a trade takes in the archive, its row and its key's entry,
	// as measured on Postgres 17 (TestTradeArchiveSize): what the storage cap counts. Some
	// 60 of it is the key's pages left half full, as fills keep trades newest first.
	ArchiveTradeBytes = 260
)

// TradeArchive keeps markets' past trades, each market and token once, by a number.
type TradeArchive struct {
	db *DB
}

func NewTradeArchive(db *DB) *TradeArchive {
	return &TradeArchive{db: db}
}

// queryRow is one row's query, on the transaction in ctx or the pool: both take one.
func (r *TradeArchive) queryRow(ctx context.Context, q string, args ...any) *sql.Row {
	return r.db.conn(ctx).(interface {
		QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	}).QueryRowContext(ctx, q, args...)
}

func (r *TradeArchive) Spans(ctx context.Context, market domain.MarketID) ([]ports.ArchiveSpan, error) {
	rows, err := r.db.conn(ctx).QueryContext(ctx, `
		SELECT s.id, s.since, s.until, s.cursor, s.first
		FROM archive_spans s JOIN archive_markets m ON m.id = s.market
		WHERE m.market = $1
		ORDER BY s.since, s.id`, string(market))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []ports.ArchiveSpan

	for rows.Next() {
		var s ports.ArchiveSpan
		if err := rows.Scan(&s.ID, &s.Since, &s.Until, &s.Cursor, &s.First); err != nil {
			return nil, err
		}

		s.Since, s.Until = s.Since.UTC(), s.Until.UTC()
		out = append(out, s)
	}

	return out, rows.Err()
}

func (r *TradeArchive) SaveFill(ctx context.Context, f ports.ArchiveFill) (int64, int64, error) {
	var spanID, added int64

	if f.Span != nil {
		spanID = f.Span.ID
	}

	err := r.db.WithinTx(ctx, func(ctx context.Context) error {
		id, err := r.marketID(ctx, f.Market, f.Trades)
		if err != nil {
			return err
		}

		if added, err = r.insertTrades(ctx, id, f.Trades); err != nil {
			return err
		}

		if added > 0 {
			if _, err := r.db.conn(ctx).ExecContext(ctx, `UPDATE archive_markets SET trades = trades + $2 WHERE id = $1`, id, added); err != nil {
				return err
			}
		}

		if len(f.Merged) > 0 {
			if _, err := r.db.conn(ctx).ExecContext(ctx, `DELETE FROM archive_spans WHERE market = $1 AND id = ANY($2::bigint[])`, id, f.Merged); err != nil {
				return err
			}
		}

		if f.Span != nil {
			spanID, err = r.saveSpan(ctx, id, *f.Span)
		}

		return err
	})
	if err != nil {
		return 0, 0, err
	}

	return spanID, added, nil
}

// marketID is the market's number, given the first time it is kept, with its title and
// slugs from its trades.
func (r *TradeArchive) marketID(ctx context.Context, market domain.MarketID, trades []ports.ArchiveTrade) (int64, error) {
	var title, slug, eventSlug string

	for _, t := range trades {
		if t.Title != "" {
			title, slug, eventSlug = t.Title, t.Slug, t.EventSlug
			break
		}
	}

	var id int64

	err := r.queryRow(ctx, `
		INSERT INTO archive_markets AS m (market, title, slug, event_slug, read_at) VALUES ($1, $2, $3, $4, now())
		ON CONFLICT (market) DO UPDATE SET
			title = CASE WHEN m.title = '' THEN EXCLUDED.title ELSE m.title END,
			slug = CASE WHEN m.slug = '' THEN EXCLUDED.slug ELSE m.slug END,
			event_slug = CASE WHEN m.event_slug = '' THEN EXCLUDED.event_slug ELSE m.event_slug END
		RETURNING id`, string(market), title, slug, eventSlug).Scan(&id)

	return id, err
}

// tokenIDs are the numbers of the trades' tokens, each given one the first time it is
// seen, with its outcome.
func (r *TradeArchive) tokenIDs(ctx context.Context, market int64, trades []ports.ArchiveTrade) (map[domain.TokenID]int64, error) {
	outcomes := make(map[domain.TokenID]string)
	for _, t := range trades {
		if _, ok := outcomes[t.TokenID]; !ok || outcomes[t.TokenID] == "" {
			outcomes[t.TokenID] = t.Outcome
		}
	}

	tokens := make([]string, 0, len(outcomes))
	labels := make([]string, 0, len(outcomes))

	for t, o := range outcomes {
		tokens = append(tokens, string(t))
		labels = append(labels, o)
	}

	// Only the new ones are inserted: one conflicting would use up a number all the same.
	_, err := r.db.conn(ctx).ExecContext(ctx, `
		INSERT INTO archive_tokens (market, token_id, outcome)
		SELECT $1, t, o FROM unnest($2::text[], $3::text[]) AS x (t, o)
		WHERE NOT EXISTS (SELECT 1 FROM archive_tokens k WHERE k.token_id = t)
		ON CONFLICT (token_id) DO NOTHING`, market, tokens, labels)
	if err != nil {
		return nil, err
	}

	rows, err := r.db.conn(ctx).QueryContext(ctx, `SELECT id, token_id FROM archive_tokens WHERE token_id = ANY($1::text[])`, tokens)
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

// insertTrades keeps the trades not kept already, and says how many were new.
func (r *TradeArchive) insertTrades(ctx context.Context, market int64, trades []ports.ArchiveTrade) (int64, error) {
	if len(trades) == 0 {
		return 0, nil
	}

	ids, err := r.tokenIDs(ctx, market, trades)
	if err != nil {
		return 0, err
	}

	var added int64

	for part := range slices.Chunk(trades, archiveTradesPerInsert) {
		n, err := r.insertPart(ctx, market, part, ids)
		if err != nil {
			return 0, err
		}

		added += n
	}

	return added, nil
}

func (r *TradeArchive) insertPart(ctx context.Context, market int64, trades []ports.ArchiveTrade, ids map[domain.TokenID]int64) (int64, error) {
	const columns = 9

	var sb strings.Builder

	sb.WriteString(`INSERT INTO archive_trades (market, at, tx, n, token, buy, price, size, wallet) VALUES `)

	args := make([]any, 0, len(trades)*columns)

	for i, t := range trades {
		token, ok := ids[t.TokenID]
		if !ok {
			return 0, fmt.Errorf("postgres: archive token %s has no number", t.TokenID)
		}

		if i > 0 {
			sb.WriteString(", ")
		}

		n := i * columns
		fmt.Fprintf(&sb, "($%d::integer, $%d::timestamptz, $%d::bytea, $%d::smallint, $%d::integer, $%d::boolean, $%d::numeric, $%d::numeric, $%d::bytea)",
			n+1, n+2, n+3, n+4, n+5, n+6, n+7, n+8, n+9)

		args = append(args, market, t.At.UTC(), packHex(t.TxHash), t.N, token, t.Side == domain.SideBuy,
			t.Price.String(), t.Size.String(), packHex(string(t.Wallet)))
	}

	sb.WriteString(` ON CONFLICT DO NOTHING`)

	res, err := r.db.conn(ctx).ExecContext(ctx, sb.String(), args...)
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}

// saveSpan keeps a span of the market, as a new one or in place of the one it was, and
// says its ID.
func (r *TradeArchive) saveSpan(ctx context.Context, market int64, s ports.ArchiveSpan) (int64, error) {
	if s.ID != 0 {
		res, err := r.db.conn(ctx).ExecContext(ctx, `
			UPDATE archive_spans SET since = $3, until = $4, cursor = $5, first = $6 WHERE id = $1 AND market = $2`,
			s.ID, market, s.Since.UTC(), s.Until.UTC(), s.Cursor, s.First)
		if err != nil {
			return 0, err
		}

		if n, err := res.RowsAffected(); err != nil || n > 0 {
			return s.ID, err
		}
		// Swept away meanwhile: kept anew.
	}

	var id int64

	err := r.queryRow(ctx, `
		INSERT INTO archive_spans (market, since, until, cursor, first) VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		market, s.Since.UTC(), s.Until.UTC(), s.Cursor, s.First).Scan(&id)

	return id, err
}

func (r *TradeArchive) Trades(ctx context.Context, market domain.MarketID, since, until time.Time, cursor string, limit int) ([]domain.Trade, string, error) {
	after, err := parseArchiveCursor(cursor)
	if err != nil {
		return nil, "", err
	}

	query := `
		SELECT t.at, t.tx, t.n, k.token_id, k.outcome, t.buy, t.price, t.size, t.wallet, m.title, m.slug, m.event_slug
		FROM archive_trades t
		JOIN archive_markets m ON m.id = t.market
		JOIN archive_tokens k ON k.id = t.token
		WHERE m.market = $1 AND t.at >= $2 AND t.at <= $3`
	args := []any{string(market), since.UTC(), until.UTC(), limit + 1}

	if after != nil {
		query += ` AND (t.at, t.tx, t.n) > ($5::timestamptz, $6::bytea, $7::smallint)`
		args = append(args, after.at, after.tx, after.n)
	}

	rows, err := r.db.conn(ctx).QueryContext(ctx, query+` ORDER BY t.at, t.tx, t.n LIMIT $4`, args...)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = rows.Close() }()

	var (
		out  []domain.Trade
		last archiveCursor
	)

	for rows.Next() {
		if len(out) == limit {
			return out, last.String(), rows.Close()
		}

		var (
			t           domain.Trade
			tx, wallet  []byte
			n           int
			token       string
			buy         bool
			price, size decimal.Decimal
		)

		if err := rows.Scan(&t.At, &tx, &n, &token, &t.Outcome, &buy, &price, &size, &wallet, &t.Title, &t.Slug, &t.EventSlug); err != nil {
			return nil, "", err
		}

		t.MarketID, t.TokenID, t.At = market, domain.TokenID(token), t.At.UTC()
		t.Side, t.Price, t.Size = domain.SideSell, price, size
		t.TxHash, t.Wallet = unpackHex(tx), domain.WalletAddress(unpackHex(wallet))

		if buy {
			t.Side = domain.SideBuy
		}

		out = append(out, t)
		last = archiveCursor{at: t.At, tx: tx, n: n}
	}

	return out, "", rows.Err()
}

// archiveCursor is where a page of a market's trades ended: the last trade's time,
// transaction and place in it. Its text is the three, by dots: Unix seconds, hex and n.
type archiveCursor struct {
	at time.Time
	tx []byte
	n  int
}

func (c archiveCursor) String() string {
	return fmt.Sprintf("%d.%x.%d", c.at.Unix(), c.tx, c.n)
}

func parseArchiveCursor(s string) (*archiveCursor, error) {
	if s == "" {
		return nil, nil //nolint:nilnil // no cursor: from the start
	}

	bad := fmt.Errorf("%w: cursor %q is not one a page gave", domain.ErrInvalidInput, s)

	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return nil, bad
	}

	sec, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return nil, bad
	}

	tx, err := hex.DecodeString(parts[1])
	if err != nil {
		return nil, bad
	}

	n, err := strconv.Atoi(parts[2])
	if err != nil || n < 0 || n > 1<<15-1 {
		return nil, bad
	}

	return &archiveCursor{at: time.Unix(sec, 0).UTC(), tx: tx, n: n}, nil
}

// packHex is a 0x hex string's bytes, as a transaction hash or an address is kept; any
// other text is kept as it is.
func packHex(s string) []byte {
	if h, ok := strings.CutPrefix(s, "0x"); ok && h != "" {
		if b, err := hex.DecodeString(h); err == nil && (len(b) == 20 || len(b) == 32) {
			return b
		}
	}

	return []byte(s)
}

// unpackHex is what packHex kept, as text again.
func unpackHex(b []byte) string {
	if len(b) == 20 || len(b) == 32 {
		return "0x" + hex.EncodeToString(b)
	}

	return string(b)
}

func (r *TradeArchive) Touch(ctx context.Context, market domain.MarketID, at time.Time) error {
	_, err := r.db.conn(ctx).ExecContext(ctx, `UPDATE archive_markets SET read_at = $2 WHERE market = $1 AND read_at < $2`, string(market), at.UTC())

	return err
}

func (r *TradeArchive) Usage(ctx context.Context) (ports.ArchiveUsage, error) {
	var u ports.ArchiveUsage

	err := r.queryRow(ctx, `
		SELECT count(*), coalesce(sum(trades), 0)::bigint,
			(SELECT sum(pg_total_relation_size(c))::bigint FROM unnest(ARRAY[
				'archive_trades', 'archive_spans', 'archive_tokens', 'archive_markets']::regclass[]) c)
		FROM archive_markets`).Scan(&u.Markets, &u.Trades, &u.Disk)
	u.Bytes = u.Trades * ArchiveTradeBytes

	return u, err
}

func (r *TradeArchive) EvictLeastRead(ctx context.Context, except []domain.MarketID) (domain.MarketID, int64, bool, error) {
	keep := make([]string, len(except))
	for i, m := range except {
		keep[i] = string(m)
	}

	var (
		market string
		trades int64
	)

	err := r.queryRow(ctx, `
		DELETE FROM archive_markets WHERE id = (
			SELECT id FROM archive_markets WHERE market <> ALL($1::text[]) ORDER BY read_at, id LIMIT 1
		) RETURNING market, trades`, keep).Scan(&market, &trades)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, false, nil
	}

	if err != nil {
		return "", 0, false, err
	}

	return domain.MarketID(market), trades, true, nil
}

// Sweep works a market at a time, along each one's key: Postgres 17 has no index on the
// trades' time alone to go by, and one would take room in every row.
func (r *TradeArchive) Sweep(ctx context.Context, before time.Time) (int64, error) {
	before = before.UTC()

	rows, err := r.db.conn(ctx).QueryContext(ctx, `
		SELECT DISTINCT market FROM archive_spans WHERE since < $1
		UNION SELECT id FROM archive_markets WHERE trades > 0 AND id NOT IN (SELECT market FROM archive_spans)`, before)
	if err != nil {
		return 0, err
	}

	var markets []int64

	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, err
		}

		markets = append(markets, id)
	}

	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}

	var dropped int64

	for _, id := range markets {
		n, err := r.sweepMarket(ctx, id, before)
		if err != nil {
			return dropped, err
		}

		dropped += n
	}

	return dropped, nil
}

func (r *TradeArchive) sweepMarket(ctx context.Context, market int64, before time.Time) (int64, error) {
	var dropped int64

	err := r.db.WithinTx(ctx, func(ctx context.Context) error {
		res, err := r.db.conn(ctx).ExecContext(ctx, `DELETE FROM archive_trades WHERE market = $1 AND at < $2`, market, before)
		if err != nil {
			return err
		}

		if dropped, err = res.RowsAffected(); err != nil {
			return err
		}

		if _, err := r.db.conn(ctx).ExecContext(ctx, `UPDATE archive_markets SET trades = greatest(trades - $2, 0) WHERE id = $1`, market, dropped); err != nil {
			return err
		}

		if _, err := r.db.conn(ctx).ExecContext(ctx, `DELETE FROM archive_spans WHERE market = $1 AND until < $2`, market, before); err != nil {
			return err
		}

		// Trades were dropped from before the span's start: the market's first is gone.
		_, err = r.db.conn(ctx).ExecContext(ctx, `UPDATE archive_spans SET since = $2, first = false WHERE market = $1 AND since < $2`, market, before)

		return err
	})

	return dropped, err
}
