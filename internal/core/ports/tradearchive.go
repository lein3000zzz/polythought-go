package ports

import (
	"context"
	"errors"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// TradeArchive is markets' past trades, kept as they are read from Polymarket, as far back
// as the admin lets. What it does not hold yet it fills in the background, a market at a
// time, while it answers with what it has. Backtests read trades through it.
type TradeArchive interface {
	ArchivedTrades(ctx context.Context, q ArchiveQuery) (ArchivePage, error)
}

// ArchiveQuery asks for a market's trades from Since to Until, both included, to the
// second.
type ArchiveQuery struct {
	Market domain.MarketID
	Since  time.Time
	Until  time.Time // zero: as late as the archive goes
	Cursor string    // where a page before ended
	Limit  int       // 0 for the default
	// Wait is how long to wait for the trades not held yet to be filled before answering
	// with what is held; 0 answers at once.
	Wait time.Duration
}

// ArchivePage is a page of a market's archived trades, the oldest first.
type ArchivePage struct {
	Trades []domain.Trade
	Next   string // where the next page starts; empty on the last
	// Since and Until are the window served: Since no further back than the archive goes,
	// Until no later than a minute ago, as Polymarket takes some seconds to list a trade.
	Since, Until time.Time
	// Complete says every trade of the window is held. Until then a page may miss some.
	Complete bool
	// HeldFrom is where the trades held without a gap up to Until start; zero while none
	// are.
	HeldFrom time.Time
	// Filling says a fill of the market is running or waiting for its turn.
	Filling bool
	// Failed says why the market's last fill stopped short, if it did.
	Failed string
}

// ArchiveUsage is what the trade archive holds.
type ArchiveUsage struct {
	Markets int64
	Trades  int64
	// Bytes is what the trades take by the archive's own measure, which its cap is
	// held to; Disk what its tables take on disk, space freed but not yet reused included.
	Bytes, Disk int64
}

// ArchiveStatus is what the trade archive holds and does, for admins.
type ArchiveStatus struct {
	ArchiveUsage
	Cap     int64 // bytes its trades may take
	Running int   // fills running
	Queued  int   // fills waiting for their turn
}

// MarketTradeFeed is a market's trades on Polymarket, newest first: the trade archive's
// source.
type MarketTradeFeed interface {
	// MarketTradePage is a page of a market's trades from cursor, the newest first for
	// none, and where the next page starts: empty after the market's first trade. A cursor
	// Polymarket no longer takes is ErrStaleCursor.
	MarketTradePage(ctx context.Context, market domain.MarketID, cursor string) (MarketTradePage, error)
}

type MarketTradePage struct {
	Trades []domain.Trade
	Next   string
}

// ErrStaleCursor is a cursor the source no longer takes.
var ErrStaleCursor = errors.New("the cursor is no longer taken")

// ArchiveSpan is a span of a market's trades the archive holds whole: every trade from
// Since to Until, both included, to the second.
type ArchiveSpan struct {
	ID           int64 // 0 for one not kept yet
	Since, Until time.Time
	// Cursor is the source's, to page back from: its pages reach every trade before Since.
	// Empty for none, the pages then starting from the newest trade.
	Cursor string
	// First says the market's first trade is in it: there are none before Since.
	First bool
}

// ArchiveTrade is a trade to keep, and its place among its transaction's trades in the
// market, 0 for the first: with its time and transaction, what tells it from any other.
type ArchiveTrade struct {
	domain.Trade
	N int
}

// ArchiveFill is what a page of a fill keeps for a market.
type ArchiveFill struct {
	Market domain.MarketID
	Trades []ArchiveTrade
	// Span is the span the fill grew, kept or added; nil while it holds no whole second.
	Span *ArchiveSpan
	// Merged are the spans grown into it, to drop.
	Merged []int64
}

// TradeArchiveRepository keeps the trade archive: markets' trades, and the spans of them
// held whole.
type TradeArchiveRepository interface {
	// Spans are a market's spans, the oldest first.
	Spans(ctx context.Context, market domain.MarketID) ([]ArchiveSpan, error)
	// SaveFill keeps a page of a fill at once: its trades, but those kept already, and its
	// span. It says the span's ID and how many trades were new.
	SaveFill(ctx context.Context, f ArchiveFill) (spanID int64, added int64, err error)
	// Trades are a market's trades from since to until, both included, the oldest first,
	// at most limit of them after the cursor a page before gave, and the cursor after them
	// while more follow.
	Trades(ctx context.Context, market domain.MarketID, since, until time.Time, cursor string, limit int) ([]domain.Trade, string, error)
	// Touch marks a market as read then, if the archive holds it.
	Touch(ctx context.Context, market domain.MarketID, at time.Time) error
	Usage(ctx context.Context) (ArchiveUsage, error)
	// EvictLeastRead drops the market read longest ago, whole, but those in except, and
	// says which it was and how many trades went with it; false when there was none to drop.
	EvictLeastRead(ctx context.Context, except []domain.MarketID) (domain.MarketID, int64, bool, error)
	// Sweep drops the trades from before then, and the spans' parts before it, and says
	// how many trades it dropped.
	Sweep(ctx context.Context, before time.Time) (int64, error)
}
