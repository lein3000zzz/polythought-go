package code

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// historyPoints is about how many points a price history gives: the window is cut into
// as many buckets, each a minute at least and a day at most, as the API takes.
const historyPoints = 500

// windows are the spans a price history may cover back from now; max is the whole of it.
var windows = map[string]time.Duration{
	"1h": time.Hour, "6h": 6 * time.Hour, "1d": 24 * time.Hour, "1w": 7 * 24 * time.Hour, "1m": maxSpan,
}

// maxSpan is the longest a start and an end may be apart, as long as the longest window:
// the API gives at most 15 days a request, so a longer span is several of them.
const maxSpan = 30 * 24 * time.Hour

const windowMax = "max"

// priceHistory answers priceHistory.get: an outcome's prices over a window back from now,
// or from start until end, oldest first.
func (s *Service) priceHistory(ctx context.Context, raw json.RawMessage, now time.Time) (any, error) {
	var args struct {
		TokenID string     `json:"tokenId"`
		Window  string     `json:"window"`
		Start   *time.Time `json:"start"`
		End     *time.Time `json:"end"`
	}

	if err := decode(raw, &args); err != nil {
		return nil, err
	}

	if strings.TrimSpace(args.TokenID) == "" {
		return nil, errors.New("give an outcome's token ID")
	}

	f, err := historyFilter(args.Window, args.Start, args.End, now)
	if err != nil {
		return nil, err
	}

	if s.data.History == nil {
		return nil, errors.New("there is no price history here")
	}

	f.TokenID = domain.TokenID(strings.TrimSpace(args.TokenID))

	page, err := s.data.History.PriceHistory(ctx, f)
	if err != nil {
		return nil, err
	}

	points := slices.SortedStableFunc(slices.Values(page.Items), func(a, b domain.PricePoint) int { return a.At.Compare(b.At) })

	out := make([]map[string]any, len(points))
	for i, p := range points {
		out[i] = map[string]any{"at": p.At.UTC(), "price": p.Price}
	}

	return out, nil
}

// historyFilter reads which prices are asked for: a window back from now, 1d unless
// given, or a start and an end, now unless given.
func historyFilter(window string, start, end *time.Time, now time.Time) (ports.PriceHistoryFilter, error) {
	if start != nil || end != nil {
		switch {
		case window != "":
			return ports.PriceHistoryFilter{}, errors.New("give a window or a start, not both")
		case start == nil:
			return ports.PriceHistoryFilter{}, errors.New("give a start with an end")
		}

		until := now
		if end != nil {
			until = *end
		}

		switch span := until.Sub(*start); {
		case span <= 0:
			return ports.PriceHistoryFilter{}, fmt.Errorf("start, %s, must come before end, %s", start.UTC().Format(time.RFC3339), until.UTC().Format(time.RFC3339))
		case span > maxSpan:
			return ports.PriceHistoryFilter{}, errors.New("give a start and an end at most 30 days apart; the window max gives the whole history")
		}

		f := ports.PriceHistoryFilter{Since: *start, Bucket: bucket(until.Sub(*start))}
		if end != nil {
			f.Until = *end
		}

		return f, nil
	}

	switch d, ok := windows[window]; {
	case window == "":
		return ports.PriceHistoryFilter{Since: now.Add(-windows["1d"]), Bucket: bucket(windows["1d"])}, nil
	case window == windowMax:
		return ports.PriceHistoryFilter{}, nil // the whole history, at the API's own resolution
	case ok:
		return ports.PriceHistoryFilter{Since: now.Add(-d), Bucket: bucket(d)}, nil
	default:
		return ports.PriceHistoryFilter{}, fmt.Errorf("window must be 1h, 6h, 1d, 1w, 1m or max, not %q", window)
	}
}

// bucket is the resolution for a span: about historyPoints points over it, within what
// the API takes.
func bucket(span time.Duration) time.Duration {
	return min(max(span/historyPoints, time.Minute), 24*time.Hour).Truncate(time.Second)
}
