// Package quotes records the best bid and ask of the outcome tokens workflows use, from
// the live market stream. Polymarket keeps no history of its order books, and a backtest
// needs to know whether a fill was there to be had: price history gives midpoints only.
package quotes

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// How long a token stays in use after it last was: watched by a workflow or its book
// read, or ordered.
const (
	UsedFor    = 48 * time.Hour
	OrderedFor = 7 * 24 * time.Hour
)

// RewriteEvery is how often a recorded token's quote is written though it did not change:
// a backtest takes a quote with no row for longer than this, and some slack, as a gap in
// recording rather than a quiet market.
const RewriteEvery = time.Hour

const (
	defaultChunk = 50  // tokens a feed subscription
	booksChunk   = 100 // tokens a book read, for the first quotes
	// usedPerRecorded bounds the tokens kept in use to so many times those recorded: past
	// it, the ones used longest ago are forgotten.
	usedPerRecorded = 10
)

// Settings are the admin's, as they are now.
type Settings struct {
	On        bool
	MaxTokens int           // the most tokens recorded at once
	Keep      time.Duration // how long quotes are kept
}

type Deps struct {
	// Feed is the market hub itself, not what Feed gives workflows. Books are read once for
	// each token as its recording starts, as the hub gives a book snapshot only to a token's
	// first subscriber; optional.
	Feed  ports.MarketFeed
	Books ports.OrderBookReader
	Repo  ports.QuoteRepository
	// Orders are the tokens ordered lately, read once as the recorder starts, so a restart
	// forgets none of them; optional.
	Orders   ports.OrderedTokens
	Settings func() Settings
	Logger   logging.Logger
	Now      func() time.Time
	// Chunk is how many tokens one feed subscription holds, no more than the feed takes;
	// 0 for 50.
	Chunk int
}

// Recorder follows the tokens workflows use and keeps their best bid and ask, a row a
// token a minute at most: the minute's last quote, where it changed, and at least one an
// hour while it records the token.
type Recorder struct {
	d    Deps
	log  logging.Logger
	wake chan struct{}

	mu     sync.Mutex
	used   map[domain.TokenID]*use
	quotes map[domain.TokenID]*quote // the recorded tokens'

	subs []*chunk // only the loop changes them, or a test in its place
}

// use is how a token is in use.
type use struct {
	held  int       // the workflows' subscriptions watching it now
	until time.Time // in use until then, held or not
	last  time.Time // when it last was, to choose by under the cap
}

// quote is a recorded token's quote: the latest, and the one written last.
type quote struct {
	cur       domain.Quote
	seen      bool // cur came from the market
	saved     domain.Quote
	written   bool
	writtenAt time.Time // when it was last written
	gone      bool      // no longer recorded: written once more if it changed, then dropped
}

type chunk struct {
	sub    ports.FeedSubscription
	tokens []domain.TokenID
}

func New(d Deps) *Recorder {
	if d.Now == nil {
		d.Now = time.Now
	}

	if d.Chunk <= 0 {
		d.Chunk = defaultChunk
	}

	return &Recorder{
		d:      d,
		log:    d.Logger.With("component", "quotes"),
		wake:   make(chan struct{}, 1),
		used:   make(map[domain.TokenID]*use),
		quotes: make(map[domain.TokenID]*quote),
	}
}

// Run records until ctx is done: it follows the tokens in use as they change, and writes
// what changed every minute.
func (r *Recorder) Run(ctx context.Context) {
	r.seed(ctx)

	t := time.NewTicker(time.Minute)
	defer t.Stop()

	defer func() {
		r.stop()

		// What changed since the last minute, while the database still takes it.
		flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()

		r.Flush(flushCtx)
	}()

	for {
		r.Reconcile(ctx)

		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		case <-t.C:
			r.Flush(ctx)
		}
	}
}

// seed marks the tokens ordered lately as in use, as long after their latest order as an
// order keeps one.
func (r *Recorder) seed(ctx context.Context) {
	if r.d.Orders == nil {
		return
	}

	ordered, err := r.d.Orders.TokensOrdered(ctx, r.d.Now().Add(-OrderedFor))
	if err != nil {
		if ctx.Err() == nil {
			r.log.Warn(ctx, "Tokens ordered lately not read: recorded once used again", logging.Err(err))
		}

		return
	}

	for token, at := range ordered {
		r.Ordered(token, at)
	}
}

// Used marks tokens as in use now, for UsedFor.
func (r *Recorder) Used(tokens ...domain.TokenID) {
	now := r.d.Now()
	r.mark(tokens, now, now.Add(UsedFor), 0)
}

// Ordered marks a token as in use from an order placed then, for OrderedFor.
func (r *Recorder) Ordered(token domain.TokenID, at time.Time) {
	if at.IsZero() {
		at = r.d.Now()
	}

	r.mark([]domain.TokenID{token}, at, at.Add(OrderedFor), 0)
}

// hold marks tokens as watched, until release says one watch of them ended; then they
// stay in use for UsedFor.
func (r *Recorder) hold(tokens []domain.TokenID) {
	now := r.d.Now()
	r.mark(tokens, now, now.Add(UsedFor), 1)
}

func (r *Recorder) release(tokens []domain.TokenID) {
	now := r.d.Now()
	r.mark(tokens, now, now.Add(UsedFor), -1)
}

func (r *Recorder) mark(tokens []domain.TokenID, at, until time.Time, held int) {
	fresh := false

	r.mu.Lock()

	for _, t := range tokens {
		if t == "" {
			continue
		}

		u := r.used[t]
		if u == nil {
			u = &use{}
			r.used[t] = u
			fresh = true
		}

		u.held = max(0, u.held+held)

		if until.After(u.until) {
			u.until = until
		}

		if at.After(u.last) {
			u.last = at
		}
	}

	r.mu.Unlock()

	if fresh {
		r.Wake()
	}
}

// Wake has the recorder look again at once at what to record, as when the admin's
// settings changed.
func (r *Recorder) Wake() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Reconcile forgets the tokens no longer in use, and subscribes the feed to those to
// record: as many as the admin lets, the watched first, then those used last. Off, it
// records none.
func (r *Recorder) Reconcile(ctx context.Context) {
	want := r.choose(r.d.Settings())

	keep := make(map[domain.TokenID]bool, len(want))
	for _, t := range want {
		keep[t] = true
	}

	// A chunk with a token to drop goes. Its other tokens move to new chunks, subscribed
	// before it closes, so the hub never unsubscribes them from the stream in between.
	var (
		kept, dirty []*chunk
		has         = make(map[domain.TokenID]bool, len(want))
		add, fresh  []domain.TokenID
	)

	for _, c := range r.subs {
		if slices.ContainsFunc(c.tokens, func(t domain.TokenID) bool { return !keep[t] }) {
			dirty = append(dirty, c)
			continue
		}

		kept = append(kept, c)

		for _, t := range c.tokens {
			has[t] = true
		}
	}

	for _, t := range want {
		if !has[t] {
			add = append(add, t)
		}
	}

	for part := range slices.Chunk(add, r.d.Chunk) {
		started := r.track(part)

		c, err := r.subscribe(ctx, part)
		if err != nil {
			if ctx.Err() == nil {
				r.log.Warn(ctx, "Quotes not recorded for some tokens: tried again in a minute", "tokens", len(part), logging.Err(err))
			}

			r.untrack(started)

			continue
		}

		kept = append(kept, c)
		fresh = append(fresh, started...)
	}

	var dropped []domain.TokenID

	for _, c := range dirty {
		c.sub.Close()

		for _, t := range c.tokens {
			if !keep[t] {
				dropped = append(dropped, t)
			}
		}
	}

	r.untrack(dropped)
	r.subs = kept

	r.first(ctx, fresh)
}

// choose forgets the tokens no longer in use and says which of the rest to record.
func (r *Recorder) choose(s Settings) []domain.TokenID {
	now := r.d.Now()

	r.mu.Lock()
	defer r.mu.Unlock()

	type candidate struct {
		token domain.TokenID
		use   *use
	}

	all := make([]candidate, 0, len(r.used))

	for t, u := range r.used {
		if u.held == 0 && !now.Before(u.until) {
			delete(r.used, t)
			continue
		}

		all = append(all, candidate{t, u})
	}

	slices.SortFunc(all, func(a, b candidate) int {
		if c := cmp.Compare(min(b.use.held, 1), min(a.use.held, 1)); c != 0 {
			return c
		}

		if c := b.use.last.Compare(a.use.last); c != 0 {
			return c
		}

		return cmp.Compare(a.token, b.token)
	})

	// Far past the cap, the tokens used longest ago are forgotten, so the map stays
	// bounded however many are read. Watched ones never are.
	limit := max(s.MaxTokens, 1) * usedPerRecorded
	for len(all) > limit && all[len(all)-1].use.held == 0 {
		delete(r.used, all[len(all)-1].token)
		all = all[:len(all)-1]
	}

	if !s.On {
		return nil
	}

	out := make([]domain.TokenID, min(len(all), max(s.MaxTokens, 0)))
	for i := range out {
		out[i] = all[i].token
	}

	return out
}

func (r *Recorder) subscribe(ctx context.Context, tokens []domain.TokenID) (*chunk, error) {
	sub, err := r.d.Feed.Subscribe(ctx, tokens)
	if err != nil {
		return nil, err
	}

	go func() {
		for u := range sub.Updates() {
			r.apply(u)
		}
	}()

	return &chunk{sub: sub, tokens: slices.Clone(tokens)}, nil
}

// track starts keeping quotes for tokens, and says which were not kept already.
func (r *Recorder) track(tokens []domain.TokenID) []domain.TokenID {
	r.mu.Lock()
	defer r.mu.Unlock()

	var started []domain.TokenID

	for _, t := range tokens {
		if q := r.quotes[t]; q != nil {
			q.gone = false
			continue
		}

		r.quotes[t] = &quote{}
		started = append(started, t)
	}

	return started
}

// untrack ends keeping quotes for tokens, once what changed is written.
func (r *Recorder) untrack(tokens []domain.TokenID) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, t := range tokens {
		if q := r.quotes[t]; q != nil {
			q.gone = true
		}
	}
}

// first reads the books of tokens just recorded, for a quote to start from: a quiet
// market can go hours without a change the stream would tell.
func (r *Recorder) first(ctx context.Context, tokens []domain.TokenID) {
	if r.d.Books == nil {
		return
	}

	for part := range slices.Chunk(tokens, booksChunk) {
		books, err := r.d.Books.OrderBooks(ctx, part...)
		if err != nil {
			if ctx.Err() == nil {
				r.log.Warn(ctx, "First quotes not read: recorded from the market's next change", "tokens", len(part), logging.Err(err))
			}

			continue
		}

		r.books(books)
	}
}

// books takes the best bid and ask of books read, for the tokens recorded.
func (r *Recorder) books(books []domain.OrderBook) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, b := range books {
		r.set(quoteOf(b))
	}
}

// stop closes every subscription, as the recorder ends.
func (r *Recorder) stop() {
	var all []domain.TokenID

	for _, c := range r.subs {
		c.sub.Close()
		all = append(all, c.tokens...)
	}

	r.untrack(all)
	r.subs = nil
}

// apply takes the best bid and ask an update gives, for the tokens recorded.
func (r *Recorder) apply(u domain.MarketUpdate) {
	r.mu.Lock()
	defer r.mu.Unlock()

	switch e := u.(type) {
	case domain.BookSnapshot:
		r.set(quoteOf(e.OrderBook))

	case domain.BookChanges:
		for _, c := range e.Changes {
			st := r.quotes[c.TokenID]
			if st == nil {
				continue // the market's other outcome, not recorded
			}

			r.set(domain.Quote{
				TokenID: c.TokenID,
				Bid:     best(st.cur.Bid, c.BestBid, c, domain.SideBuy),
				Ask:     best(st.cur.Ask, c.BestAsk, c, domain.SideSell),
				At:      e.At,
			})
		}

	case domain.QuoteUpdate:
		st := r.quotes[e.TokenID]
		if st == nil {
			return
		}

		r.set(domain.Quote{
			TokenID: e.TokenID,
			Bid:     best(st.cur.Bid, e.BestBid, domain.LevelChange{}, domain.SideBuy),
			Ask:     best(st.cur.Ask, e.BestAsk, domain.LevelChange{}, domain.SideSell),
			At:      e.At,
		})
	}
}

func quoteOf(b domain.OrderBook) domain.Quote {
	q := domain.Quote{TokenID: b.TokenID, At: b.At}

	if bid, ok := b.BestBid(); ok {
		q.Bid = bid
	}

	if ask, ok := b.BestAsk(); ok {
		q.Ask = ask
	}

	return q
}

// best is a side's best level after a change, at the price the feed says is best: with
// the size the change gave it if it changed that very level, else the size known before
// if the best price stayed, else no size, as the feed did not say it. A zero price is a
// side with no orders.
func best(before domain.Level, price decimal.Decimal, c domain.LevelChange, side domain.Side) domain.Level {
	switch {
	case price.IsZero():
		return domain.Level{}
	case c.Side == side && c.Price.Equal(price):
		return domain.Level{Price: price, Size: c.Size}
	case before.Price.Equal(price):
		return domain.Level{Price: price, Size: before.Size}
	default:
		return domain.Level{Price: price}
	}
}

// set keeps q as its token's latest quote, if the token is recorded and q is no older
// than the quote it has. The caller holds the lock.
func (r *Recorder) set(q domain.Quote) {
	st := r.quotes[q.TokenID]
	if st == nil || st.gone {
		return
	}

	if q.At.IsZero() {
		q.At = r.d.Now()
	}

	q.At = q.At.UTC()

	if st.seen && q.At.Before(st.cur.At) {
		return
	}

	st.cur, st.seen = q, true
}

// Flush writes each recorded token's latest quote where it changed since the last one
// written, as its minute's; and one that did not change for RewriteEvery again, as now's,
// to say it still held.
func (r *Recorder) Flush(ctx context.Context) {
	now := r.d.Now().UTC()

	r.mu.Lock()

	var batch []domain.Quote

	for t, st := range r.quotes {
		switch {
		case st.seen && (!st.written || !same(st.cur, st.saved)):
			batch = append(batch, st.cur)
		case st.seen && !st.gone && now.Sub(st.writtenAt) >= RewriteEvery:
			still := st.cur
			still.At = now
			batch = append(batch, still)
		case st.gone:
			delete(r.quotes, t)
		}
	}

	r.mu.Unlock()

	if len(batch) == 0 {
		return
	}

	err := r.d.Repo.SaveQuotes(ctx, batch)

	r.mu.Lock()
	defer r.mu.Unlock()

	for _, q := range batch {
		st := r.quotes[q.TokenID]

		switch {
		case st == nil:
		case st.gone:
			delete(r.quotes, q.TokenID) // written or not, it is no longer recorded
		case err == nil:
			st.saved, st.written, st.writtenAt = q, true, now
		}
	}

	if err != nil && ctx.Err() == nil {
		r.log.Warn(ctx, "Quotes not written: tried again in a minute", "tokens", len(batch), logging.Err(err))
	}
}

// same reports whether two quotes have the same best levels, whenever they were.
func same(a, b domain.Quote) bool {
	return a.Bid.Price.Equal(b.Bid.Price) && a.Bid.Size.Equal(b.Bid.Size) &&
		a.Ask.Price.Equal(b.Ask.Price) && a.Ask.Size.Equal(b.Ask.Size)
}

// Sweep drops the quotes kept longer than the admin keeps them.
func (r *Recorder) Sweep(ctx context.Context) {
	keep := r.d.Settings().Keep
	if keep <= 0 {
		return
	}

	dropped, err := r.d.Repo.SweepQuotes(ctx, r.d.Now().Add(-keep))
	if err != nil {
		if ctx.Err() == nil {
			r.log.Warn(ctx, "Quotes not swept", logging.Err(err))
		}

		return
	}

	if dropped > 0 {
		r.log.Info(ctx, "Quotes swept", "rows", dropped)
	}
}

// RunSweeper sweeps every interval until ctx is done.
func (r *Recorder) RunSweeper(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()

	for {
		r.Sweep(ctx)

		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
