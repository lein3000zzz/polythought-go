package tradearchive

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

var errEmptyPages = errors.New("polymarket gave empty pages with more to come: ask again later")

// fillWalk is a walk back through a market's trades, a page at a time, the newest first: it
// grows a span down from where it starts, the newest trade or a span's cursor, and takes in
// the spans it reaches, going on from their cursors. Each page is kept as it comes, with the
// span as far as it holds whole seconds, so a walk cut short keeps what it read.
type fillWalk struct {
	a      *Archive
	market domain.MarketID

	run    ports.ArchiveSpan   // the span it grows
	whole  bool                // run holds a whole second at least: Since <= Until
	dirty  bool                // run changed since it was kept
	cursor string              // where the next page starts; empty, the newest trade
	others []ports.ArchiveSpan // the market's spans run has not reached
	merged []int64             // spans run took in, to drop as it is kept next

	horizon   time.Time
	atHorizon bool // it read past the horizon: nothing more to read

	// seen are the trades of each transaction at the last page's oldest second, which
	// the next page may go on with, for their places among them.
	seen map[string]txSeen
}

type txSeen struct {
	at int64
	n  int
}

// newFill is a walk for the market towards hi and below: from the cursor of the lowest span
// that reaches hi, or from the newest trade where that span has none, or none reaches hi.
func (a *Archive) newFill(market domain.MarketID, spans []ports.ArchiveSpan, hi, now time.Time, s Settings) *fillWalk {
	f := &fillWalk{a: a, market: market, horizon: horizon(s, now), seen: map[string]txSeen{}}

	from := -1

	for i, sp := range spans {
		if !sp.Until.Before(hi) && (from < 0 || sp.Since.Before(spans[from].Since)) {
			from = i
		}
	}

	if from >= 0 && (spans[from].Cursor != "" || spans[from].First) {
		f.run, f.whole, f.cursor = spans[from], true, spans[from].Cursor
		f.others = slices.Delete(slices.Clone(spans), from, from+1)

		return f
	}

	// From the newest trade: whole up to Settle ago, once its pages reach that far.
	top := now.Add(-Settle).Truncate(time.Second).UTC()
	f.run = ports.ArchiveSpan{Since: top.Add(time.Second), Until: top}
	f.others = slices.Clone(spans)

	return f
}

// walk reads pages until the span holds lo whole, the market's first trade, or the
// horizon.
func (f *fillWalk) walk(ctx context.Context, lo time.Time) error {
	empty := 0

	for {
		f.reach()

		if f.whole && (f.run.First || !f.run.Since.After(lo)) {
			return f.save(ctx, nil)
		}

		if err := ctx.Err(); err != nil {
			return err
		}

		page, err := f.a.d.Feed.MarketTradePage(ctx, f.market, f.cursor)
		if err != nil {
			if errors.Is(err, ports.ErrStaleCursor) {
				// The span keeps no cursor: the next walk starts from the newest trade.
				f.run.Cursor, f.dirty = "", true
				if serr := f.save(ctx, nil); serr != nil {
					return serr
				}
			}

			return err
		}

		if err := f.take(ctx, page); err != nil {
			return err
		}

		if page.Next == "" || f.atHorizon {
			return nil
		}

		if len(page.Trades) == 0 {
			if empty++; empty == emptyPages {
				return errEmptyPages
			}
		} else {
			empty = 0
		}
	}
}

// reach takes in the spans the run overlaps or touches. One reaching further back than the
// run has the walk go on from its cursor, where it has one; where it has none, the walk
// goes on through it from where it is.
func (f *fillWalk) reach() {
	for {
		i := slices.IndexFunc(f.others, func(o ports.ArchiveSpan) bool {
			return !o.Until.Before(f.run.Since.Add(-time.Second)) && !o.Since.After(f.run.Until.Add(time.Second))
		})
		if i < 0 {
			return
		}

		o := f.others[i]
		f.others = slices.Delete(f.others, i, i+1)

		if o.Since.Before(f.run.Since) {
			f.run.Since, f.run.First = o.Since, o.First

			if o.Cursor != "" || o.First {
				f.cursor = o.Cursor
			}

			f.run.Cursor = f.cursor
		}

		if o.Until.After(f.run.Until) {
			f.run.Until = o.Until
		}

		// The first span taken in is kept as the run; the others go.
		if f.run.ID == 0 {
			f.run.ID = o.ID
		} else if o.ID != 0 {
			f.merged = append(f.merged, o.ID)
		}

		f.dirty, f.whole = true, !f.run.Since.After(f.run.Until)
	}
}

// held says a trade at the second is held already: inside the run or another span.
func (f *fillWalk) held(at time.Time) bool {
	in := func(s ports.ArchiveSpan) bool { return !at.Before(s.Since) && !at.After(s.Until) }

	return (f.whole && in(f.run)) || slices.ContainsFunc(f.others, in)
}

// take keeps a page's trades but those held already or from before the horizon, and grows
// the run down to the page's oldest second: whole above it, as the next page may go on
// with that second's other trades.
func (f *fillWalk) take(ctx context.Context, page ports.MarketTradePage) error {
	var (
		keep    = make([]ports.ArchiveTrade, 0, len(page.Trades))
		oldest  time.Time
		dropped bool
	)

	for _, t := range page.Trades {
		at := t.At.Truncate(time.Second).UTC()
		if oldest.IsZero() || at.Before(oldest) {
			oldest = at
		}

		// Its place among its transaction's trades, as the pages list them.
		n := 0
		if s, ok := f.seen[t.TxHash]; ok && s.at == at.Unix() {
			n = s.n + 1
		}

		f.seen[t.TxHash] = txSeen{at: at.Unix(), n: n}

		switch {
		case at.Before(f.horizon):
			dropped = true
		case f.held(at):
		default:
			t.At = at
			keep = append(keep, ports.ArchiveTrade{Trade: t, N: n})
		}
	}

	for tx, s := range f.seen {
		if s.at != oldest.Unix() {
			delete(f.seen, tx)
		}
	}

	if !oldest.IsZero() && oldest.Add(time.Second).Before(f.run.Since) {
		f.run.Since = oldest.Add(time.Second)
	}

	switch {
	case dropped:
		// Past the horizon: every trade from it on is held, and none before it is kept, so
		// no cursor goes on from here.
		f.run.Since, f.run.First, f.run.Cursor = f.horizon, false, ""
		f.atHorizon = true
	case page.Next == "":
		// The market's first trade: there are none before.
		switch {
		case !oldest.IsZero() && oldest.Before(f.run.Since):
			f.run.Since = oldest
		case f.run.Since.After(f.run.Until):
			f.run.Since = f.run.Until
		}

		f.run.First, f.run.Cursor = true, ""
	default:
		f.run.Cursor = page.Next
	}

	f.cursor = page.Next
	f.dirty, f.whole = true, !f.run.Since.After(f.run.Until)

	return f.save(ctx, keep)
}

// save keeps the trades, and the run where it changed and holds a whole second; then
// keeps the archive within its cap.
func (f *fillWalk) save(ctx context.Context, trades []ports.ArchiveTrade) error {
	fill := ports.ArchiveFill{Market: f.market, Trades: trades}

	if f.whole && f.dirty {
		span := f.run
		fill.Span, fill.Merged = &span, f.merged
	}

	if len(fill.Trades) == 0 && fill.Span == nil {
		return nil
	}

	id, _, err := f.a.d.Repo.SaveFill(ctx, fill)
	if err != nil {
		return err
	}

	if fill.Span != nil {
		f.run.ID, f.dirty, f.merged = id, false, nil
	}

	return f.a.fit(ctx)
}
