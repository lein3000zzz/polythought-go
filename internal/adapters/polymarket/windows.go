package polymarket

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	pm "github.com/lein3000zzz/polythought-go/pkg/clients/polymarket"
)

const (
	// tradePage is the most trades the Data API gives a request.
	tradePage = 1000

	// windowPages is the most pages a walk back to a window's start reads: 50,000 trades
	// at most. A walk stopped there gives a cursor to go on from.
	windowPages = 50

	// historySpan is the longest window, start to end, the Data API serves price history over.
	historySpan = 15 * 24 * time.Hour

	// historyCoarse is the finest bucket the Data API serves a market's whole price history
	// at; finer, the whole history is its last 30 days.
	historyCoarse = 3 * time.Hour

	// historyLong is how long a window at historyCoarse buckets or wider must be for the
	// whole history, a request or two, to cost less than its spans.
	historyLong = 4 * historySpan

	// historyPage is the most price points the Data API gives a request.
	historyPage = 10_000
)

// historyStart is where the Data API's price history begins.
var historyStart = time.Date(2022, 11, 18, 0, 0, 0, 0, time.UTC)

// windowTrades pages back through a market's trades, newest first, and keeps those inside
// the window, Since and Until both counting to the second, as the API's own bounds do on a
// wallet's trades. It drops the trades after Until and stops at the page that reaches back
// past Since, or at the limit; a limit of 0 is a full page's worth. Stopped by the limit
// with more of the window left, or after windowPages pages, it says where to go on from.
func (r *Reader) windowTrades(ctx context.Context, q pm.TradesQuery, f ports.TradeFilter) (ports.Page[domain.Trade], error) {
	want := f.Limit
	if want <= 0 {
		want = tradePage
	}

	// The first request sets every page's size: the cursor carries it. A window up to now
	// starts at once, so its pages are the limit; one that ends earlier has trades to
	// skip first, so its pages are the largest.
	q.Limit = tradePage
	if f.Until.IsZero() {
		q.Limit = min(want, tradePage)
	}

	since, until := unixOrZero(f.Since), unixOrZero(f.Until)
	at := parseTradeCursor(f.Cursor)
	out := make([]domain.Trade, 0, min(want, tradePage))

	for range windowPages {
		if err := ctx.Err(); err != nil {
			return ports.Page[domain.Trade]{}, err
		}

		q.Cursor = at.api

		page, err := r.data.Trades(ctx, q)
		if err != nil {
			return ports.Page[domain.Trade]{}, err
		}

		given, past := 0, false

		for _, t := range page.Items {
			switch {
			case since != 0 && t.Timestamp < since:
				past = true
				continue
			case until != 0 && t.Timestamp > until:
				continue
			case given < at.skip: // given by the call that stopped on this page
				given++
				continue
			case len(out) == want:
				// More of the window on this page: go on from it, past what it gave.
				return ports.Page[domain.Trade]{Items: out, NextCursor: tradeCursor{api: at.api, skip: given}.String()}, nil
			}

			out = append(out, toTrade(t))
			given++
		}

		if past || page.NextCursor == "" || len(page.Items) == 0 {
			return ports.Page[domain.Trade]{Items: out}, nil
		}

		at = tradeCursor{api: page.NextCursor}

		if len(out) == want {
			return ports.Page[domain.Trade]{Items: out, NextCursor: at.String()}, nil
		}
	}

	// The window starts further back than a walk goes: what it found, and where it stopped.
	return ports.Page[domain.Trade]{Items: out, NextCursor: at.String()}, nil
}

// tradeCursor is where a walk through a window goes on: the Data API's cursor for a page,
// and how many of that page's trades inside the window were already given. Its text is
// the API's cursor alone when there are none, or the count, a ~ and the API's cursor,
// which is base64 and so never holds a ~.
type tradeCursor struct {
	api  string
	skip int
}

func parseTradeCursor(s string) tradeCursor {
	n, api, ok := strings.Cut(s, "~")
	if skip, err := strconv.Atoi(n); ok && err == nil && skip > 0 {
		return tradeCursor{api: api, skip: skip}
	}

	return tradeCursor{api: s}
}

func (c tradeCursor) String() string {
	if c.skip == 0 {
		return c.api
	}

	return strconv.Itoa(c.skip) + "~" + c.api
}

// historyWindow reads the price history from Since to Until, or to now, a span of at
// most historySpan at a time, each span's pages in turn, and joins them: oldest first,
// each moment once, none before Since or from Until on. A long window at coarse buckets
// is read from the whole history instead (historyQueries). It keeps to the limit, which
// 0 lifts; stopped by it, the cursor is the time of the last point given, and the next
// page starts after it.
//
// A resolved market's history ends with its settlement point, at resolution_seconds 0,
// and the API puts one at the end of any window with an end, even one long before the
// market resolved. So a span's last point at resolution_seconds 0 is held back: a later
// span with points shows it was not the end, and it is dropped; otherwise it ends the
// history, as a single request over the whole window would end it.
func (r *Reader) historyWindow(ctx context.Context, q pm.PriceHistoryQuery, f ports.PriceHistoryFilter) (ports.Page[domain.PricePoint], error) {
	from, end := f.Since, f.Until
	if end.IsZero() {
		end = r.now()
	}

	if f.Cursor != "" {
		last, err := strconv.ParseInt(f.Cursor, 10, 64)
		if err != nil {
			return ports.Page[domain.PricePoint]{}, fmt.Errorf("%w: price history cursor %q", domain.ErrInvalidInput, f.Cursor)
		}

		if next := time.Unix(last+1, 0); next.After(from) {
			from = next
		}
	}

	if from.Before(historyStart) {
		from = historyStart
	}

	queries := historyQueries(q, from, end, f.Bucket)

	var (
		out   = []domain.PricePoint{}
		after = from.Unix() - 1 // the last moment given
		held  *pm.PricePoint
	)

	// take adds a point inside the window and after the last one given. It says false when
	// the limit is reached and this point is left over.
	take := func(p pm.PricePoint, as func(pm.PricePoint) domain.PricePoint) bool {
		if p.Timestamp <= after || (!f.Until.IsZero() && !time.Unix(p.Timestamp, 0).Before(f.Until)) {
			return true
		}

		if f.Limit > 0 && len(out) == f.Limit {
			return false
		}

		out, after = append(out, as(p)), p.Timestamp

		return true
	}

	full := func() ports.Page[domain.PricePoint] {
		return ports.Page[domain.PricePoint]{Items: out, NextCursor: strconv.FormatInt(after, 10)}
	}

	for i, q := range queries {
		// The whole history's points before the window are skipped, so its pages are full.
		if f.Limit > 0 && q.Interval == "" {
			q.Limit = min(f.Limit-len(out), historyPage)
		}

		for {
			if err := ctx.Err(); err != nil {
				return ports.Page[domain.PricePoint]{}, err
			}

			page, err := r.data.PriceHistory(ctx, q)
			if err != nil {
				return ports.Page[domain.PricePoint]{}, err
			}

			points := page.Items
			if len(points) > 0 {
				held = nil // the history goes on past it
			}

			// The settlement point comes on a span's last page only.
			if last := len(points) - 1; page.NextCursor == "" && last >= 0 && points[last].ResolutionSeconds == 0 {
				held, points = &points[last], points[:last]
			}

			for _, p := range points {
				if !take(p, toPricePoint) {
					return full(), nil
				}
			}

			more := page.NextCursor != "" && len(page.Items) > 0

			// At the limit with a page, a point or a span still to come: go on later.
			if f.Limit > 0 && len(out) == f.Limit && (more || held != nil || i < len(queries)-1) {
				return full(), nil
			}

			if !more {
				break
			}

			q.Cursor = page.NextCursor
		}
	}

	if held != nil && !take(*held, toSettlement) {
		return full(), nil
	}

	return ports.Page[domain.PricePoint]{Items: out}, nil
}

// historyQueries are the requests a window from from to end takes: its spans of at most
// historySpan, back to back, or, for a window longer than historyLong at historyCoarse
// buckets or wider, the whole history, the points outside the window left to the caller.
func historyQueries(q pm.PriceHistoryQuery, from, end time.Time, bucket time.Duration) []pm.PriceHistoryQuery {
	if end.Sub(from) > historyLong && bucket >= historyCoarse {
		q.Interval = historyIntervalAll
		return []pm.PriceHistoryQuery{q}
	}

	var out []pm.PriceHistoryQuery

	for start := from; start.Before(end); start = start.Add(historySpan) {
		stop := start.Add(historySpan)
		if stop.After(end) {
			stop = end
		}

		q.Start, q.End = start.Unix(), stop.Unix()
		out = append(out, q)
	}

	return out
}

var _ ports.MarketTradeFeed = (*Reader)(nil)

// MarketTradePage is a page of a market's trades, the newest first, as many as the Data API
// gives a request: the trade archive pages back with it. A cursor holds where its page
// ended, signed, and no time it was made; one the API refuses, as after a change of its
// key, it refuses as a bad request.
func (r *Reader) MarketTradePage(ctx context.Context, market domain.MarketID, cursor string) (ports.MarketTradePage, error) {
	page, err := r.data.Trades(ctx, pm.TradesQuery{Conditions: []string{string(market)}, Limit: tradePage, Cursor: cursor})
	if err != nil {
		var api *pm.APIError
		if cursor != "" && errors.As(err, &api) && api.StatusCode == http.StatusBadRequest {
			return ports.MarketTradePage{}, fmt.Errorf("%w: %w", ports.ErrStaleCursor, err)
		}

		return ports.MarketTradePage{}, err
	}

	return ports.MarketTradePage{Trades: mapSlice(page.Items, toTrade), Next: page.NextCursor}, nil
}
