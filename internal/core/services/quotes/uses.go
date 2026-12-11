package quotes

import (
	"context"
	"slices"
	"sync"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// What workflows use the market through, each telling the recorder which tokens they use
// as they do. Nothing is asked of the database or the market to know it.

// Feed is the market feed as workflows use it: the tokens a subscription watches are in
// use while it lasts, and for UsedFor after.
func (r *Recorder) Feed(feed ports.MarketFeed) ports.MarketFeed {
	return watchedFeed{MarketFeed: feed, r: r}
}

// Books is a book reader as workflows use it: the tokens whose books it read are in use
// for UsedFor, and the books give the recorded ones a quote.
func (r *Recorder) Books(books ports.OrderBookReader) ports.OrderBookReader {
	return readBooks{OrderBookReader: books, r: r}
}

// Ledger is the ledger as the trading service records orders in it: an order's token is
// in use for OrderedFor from when it was placed. Settlements are no orders.
func (r *Recorder) Ledger(ledger ports.Ledger) ports.Ledger {
	return orderLedger{Ledger: ledger, r: r}
}

type watchedFeed struct {
	ports.MarketFeed

	r *Recorder
}

func (f watchedFeed) Subscribe(ctx context.Context, tokens []domain.TokenID) (ports.FeedSubscription, error) {
	sub, err := f.MarketFeed.Subscribe(ctx, tokens)
	if err != nil {
		return nil, err
	}

	held := slices.Compact(slices.Sorted(slices.Values(tokens)))
	f.r.hold(held)

	w := &watch{FeedSubscription: sub, release: func() { f.r.release(held) }}
	// The hub ends a subscription with its ctx, whether or not it is closed.
	w.stop = context.AfterFunc(ctx, w.end)

	return w, nil
}

type watch struct {
	ports.FeedSubscription

	once    sync.Once
	stop    func() bool
	release func()
}

func (w *watch) Close() {
	w.stop()
	w.FeedSubscription.Close()
	w.end()
}

func (w *watch) end() { w.once.Do(w.release) }

type readBooks struct {
	ports.OrderBookReader

	r *Recorder
}

func (b readBooks) OrderBooks(ctx context.Context, tokenIDs ...domain.TokenID) ([]domain.OrderBook, error) {
	books, err := b.OrderBookReader.OrderBooks(ctx, tokenIDs...)
	if err != nil {
		return nil, err
	}

	// Only the books there were: a token the market does not know is never in use.
	read := make([]domain.TokenID, len(books))
	for i, book := range books {
		read[i] = book.TokenID
	}

	b.r.Used(read...)
	b.r.books(books)

	return books, nil
}

type orderLedger struct {
	ports.Ledger

	r *Recorder
}

func (l orderLedger) Record(ctx context.Context, o domain.PlacedOrder, change *ports.LedgerChange) error {
	if err := l.Ledger.Record(ctx, o, change); err != nil {
		return err
	}

	if o.Type != domain.OrderSettle {
		l.r.Ordered(o.TokenID, o.CreatedAt)
	}

	return nil
}
