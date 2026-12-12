package backtests

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/lru"
)

// Polymarket keeps a token's prices a minute apart for 7 days, 5 minutes apart for 60, 30
// minutes apart for 90, and 3 hours apart beyond.
const (
	day       = 24 * time.Hour
	gridSlack = time.Hour // how much older a period may grow while its backtest runs
)

// grainFor is the finest step of the prices Polymarket keeps for a period from from on, as
// of now: a backtest goes by it, and judges what it reads at it.
func grainFor(now, from time.Time) time.Duration {
	switch age := now.Sub(from) + gridSlack; {
	case age <= 7*day:
		return time.Minute
	case age <= 60*day:
		return 5 * time.Minute
	case age <= 90*day:
		return 30 * time.Minute
	default:
		return coarsest
	}
}

// pricesKept is how many token-days of prices are kept for every backtest to share: at a
// minute apart, about 90 KiB each.
const pricesKept = 2000

// lookBack is how far before a time a price is still taken as the price then: a quiet
// market's last.
const lookBack = 2 * day

// Prices are tokens' past prices, read a day at a time at a grain and shared by every
// backtest: a day that is over never changes. A resolved market's settlement point is
// dropped: its history puts it at the end of whatever window is asked for, even one long
// before the market resolved.
type Prices struct {
	reader ports.PriceHistoryReader
	now    func() time.Time

	cache *lru.Cache[priceKey, []domain.PricePoint]

	mu     sync.Mutex
	flight map[priceKey]*priceCall
}

type priceKey struct {
	token domain.TokenID
	grain time.Duration
	day   int64 // days since 1970, UTC
}

type priceCall struct {
	done   chan struct{}
	points []domain.PricePoint
	err    error
}

func NewPrices(reader ports.PriceHistoryReader, now func() time.Time) *Prices {
	if now == nil {
		now = time.Now
	}

	return &Prices{
		reader: reader, now: now, cache: lru.New[priceKey, []domain.PricePoint](pricesKept),
		flight: map[priceKey]*priceCall{},
	}
}

// Day is a token's prices on the UTC day t falls in, the oldest first: read once, shared by
// whoever asks meanwhile, and kept once the day is over.
func (p *Prices) Day(ctx context.Context, token domain.TokenID, grain time.Duration, t time.Time) ([]domain.PricePoint, error) {
	start := t.UTC().Truncate(day)
	key := priceKey{token: token, grain: grain, day: start.Unix() / int64(day/time.Second)}

	if points, ok := p.cache.Get(key); ok {
		return points, nil
	}

	p.mu.Lock()

	if c, ok := p.flight[key]; ok {
		p.mu.Unlock()

		select {
		case <-c.done:
			return c.points, c.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	c := &priceCall{done: make(chan struct{})}
	p.flight[key] = c
	p.mu.Unlock()

	c.points, c.err = p.read(ctx, token, grain, start, start.Add(day))

	p.mu.Lock()
	delete(p.flight, key)
	p.mu.Unlock()
	close(c.done)

	// A day still going is read again next time.
	if c.err == nil && !start.Add(day).After(p.now()) {
		p.cache.Put(key, c.points)
	}

	return c.points, c.err
}

func (p *Prices) read(ctx context.Context, token domain.TokenID, grain time.Duration, since, until time.Time) ([]domain.PricePoint, error) {
	out := []domain.PricePoint{}
	f := ports.PriceHistoryFilter{TokenID: token, Since: since, Until: until, Bucket: grain}

	for {
		page, err := p.reader.PriceHistory(ctx, f)
		if err != nil {
			return nil, err
		}

		for _, pt := range page.Items {
			if !pt.Settlement {
				out = append(out, pt)
			}
		}

		if page.NextCursor == "" || len(page.Items) == 0 {
			return out, nil
		}

		f.Cursor = page.NextCursor
	}
}

// known is when a backtest takes a price read at a grain to be known: once its bucket
// ended. Polymarket stamps each point at a bucket's edge, and does not say whether its
// price is the one at that moment or one from the bucket that starts there. A backtest
// takes the later, so its prices lag by up to a bucket, and it never sees one early. The
// bucket is the point's own, where Polymarket says, and no narrower than the grain.
func known(pt domain.PricePoint, grain time.Duration) time.Time {
	return pt.At.Add(max(pt.Bucket, grain))
}

// At is a token's last price known at t, looking back no further than lookBack: false for
// none.
func (p *Prices) At(ctx context.Context, token domain.TokenID, grain time.Duration, t time.Time) (domain.PricePoint, bool, error) {
	upto := t.Add(-grain) // a point stamped after it was not known by t

	for back := time.Duration(0); back <= lookBack; back += day {
		points, err := p.Day(ctx, token, grain, upto.Add(-back))
		if err != nil {
			return domain.PricePoint{}, false, err
		}

		// The points stamped by upto, the last first: the first of them known by t.
		i, _ := slices.BinarySearchFunc(points, upto, func(pt domain.PricePoint, upto time.Time) int {
			if pt.At.After(upto) {
				return 1
			}

			return -1
		})

		for j := i - 1; j >= 0; j-- {
			if !known(points[j], grain).After(t) {
				return points[j], true, nil
			}
		}
	}

	return domain.PricePoint{}, false, nil
}

// coarsest is the widest bucket Polymarket keeps prices at.
const coarsest = 3 * time.Hour

// Window are a token's prices that came to be known from since to until, both included,
// the oldest first.
func (p *Prices) Window(ctx context.Context, token domain.TokenID, grain time.Duration, since, until time.Time) ([]domain.PricePoint, error) {
	var out []domain.PricePoint

	// A point known at since was stamped up to a bucket before it.
	for d := since.Add(-max(grain, coarsest)).UTC().Truncate(day); d.Before(until); d = d.Add(day) {
		points, err := p.Day(ctx, token, grain, d)
		if err != nil {
			return nil, err
		}

		for _, pt := range points {
			if k := known(pt, grain); !k.Before(since) && !k.After(until) {
				out = append(out, pt)
			}
		}
	}

	return out, nil
}
