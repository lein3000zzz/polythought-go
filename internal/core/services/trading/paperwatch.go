package trading

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/logging"
	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// Paper orders resting on the book wait in the queue at their price. Each knows the shares
// ahead of it, what the book had at its price as it was placed. A live trade at its price
// uses those up first, and fills it with what it traded beyond them; a trade through its
// price fills it, its level cleared. A level that shrinks below what is ahead of an order
// means some of those left: what is ahead is never more than all that rests there.

// levelSettle is how long a size seen at an order's level waits before it cuts what is
// ahead of the order. Polymarket sends a fill's new level size a moment before the trade
// itself: by the time the size counts, the trade has come and used up what it took, so
// the two are not counted twice.
const levelSettle = 2 * time.Second

// paperWatch is what RestEvery keeps between ticks.
type paperWatch struct {
	s *Service

	orders []domain.PlacedOrder              // the open paper orders, as last read or changed since
	at     map[domain.TokenID][]int          // their places in orders, by token
	other  map[domain.TokenID]domain.TokenID // the other outcome of each order's market; "" for none
	seen   map[domain.OrderID][]sighting     // sizes seen at orders' levels, waiting to settle

	subs    []watched
	updates chan domain.MarketUpdate
}

// sighting is a size seen at an order's level, under what is ahead of it, and when.
type sighting struct {
	size decimal.Decimal
	at   time.Time
}

type watched struct {
	sub    ports.FeedSubscription
	tokens []domain.TokenID
}

// RestEvery keeps the paper orders resting on the book until ctx is done: each in the
// queue at its price, filled as the live market trades at or through it, expired at its
// time.
func (s *Service) RestEvery(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()

	w := &paperWatch{
		s: s, other: map[domain.TokenID]domain.TokenID{}, seen: map[domain.OrderID][]sighting{},
		updates: make(chan domain.MarketUpdate, 256),
	}
	defer w.stop()

	for refresh := true; ; {
		if refresh {
			w.refresh(ctx)
		}

		select {
		case <-ctx.Done():
			return
		case <-t.C:
			refresh = true
		case <-s.resting:
			refresh = true
		case u := <-w.updates:
			refresh = false

			w.update(ctx, u)
		}
	}
}

// refresh reads the open orders again, expiring those whose time came, counts the level
// sizes seen long enough ago, and watches the tokens the orders need.
func (w *paperWatch) refresh(ctx context.Context) {
	open, err := w.s.keepResting(ctx)
	if err != nil {
		if ctx.Err() == nil {
			w.s.d.Logger.Warn(ctx, "Paper resting orders not kept", logging.Err(err))
		}

		return
	}

	w.keep(open)
	w.settle(ctx)

	if w.s.d.Feed != nil {
		w.watch(ctx)
	}
}

func (w *paperWatch) keep(open []domain.PlacedOrder) {
	w.orders, w.at = open, make(map[domain.TokenID][]int, len(open))

	ids := make(map[domain.OrderID]bool, len(open))

	for i, o := range open {
		w.at[o.TokenID] = append(w.at[o.TokenID], i)
		ids[o.ID] = true
	}

	for id := range w.seen {
		if !ids[id] {
			delete(w.seen, id)
		}
	}
}

// set keeps an order as it is now.
func (w *paperWatch) set(o domain.PlacedOrder) {
	for _, i := range w.at[o.TokenID] {
		if w.orders[i].ID == o.ID {
			w.orders[i] = o
		}
	}
}

// watch subscribes the feed to the tokens of the open orders, and to the other outcome of
// each one's market, on which Polymarket tells of trades with them too; it lets go of
// subscriptions no longer needed. A subscription keeps its tokens until none is needed, so
// a token is never in two at once, nor out of all for a moment.
func (w *paperWatch) watch(ctx context.Context) {
	want := map[domain.TokenID]bool{}
	other := map[domain.TokenID]domain.TokenID{}

	for _, o := range w.orders {
		want[o.TokenID] = true

		if _, ok := other[o.TokenID]; ok {
			continue
		}

		t, ok := w.other[o.TokenID]
		if !ok {
			t, ok = w.otherOf(ctx, o)
		}

		if ok {
			other[o.TokenID] = t
		}

		if t != "" {
			want[t] = true
		}
	}

	w.other = other

	covered := map[domain.TokenID]bool{}
	kept := w.subs[:0]

	for _, ws := range w.subs {
		if !slices.ContainsFunc(ws.tokens, func(t domain.TokenID) bool { return want[t] }) {
			ws.sub.Close()
			continue
		}

		kept = append(kept, ws)

		for _, t := range ws.tokens {
			covered[t] = true
		}
	}

	w.subs = kept

	var add []domain.TokenID

	for t := range want {
		if !covered[t] {
			add = append(add, t)
		}
	}

	slices.Sort(add)

	for chunk := range slices.Chunk(add, w.s.d.FeedChunk) {
		sub, err := w.s.d.Feed.Subscribe(ctx, chunk)
		if err != nil {
			if ctx.Err() == nil {
				w.s.d.Logger.Warn(ctx, "Paper resting orders not watched", "tokens", len(chunk), logging.Err(err))
			}

			return
		}

		w.subs = append(w.subs, watched{sub: sub, tokens: slices.Clone(chunk)})

		go w.forward(ctx, sub)
	}
}

// otherOf is the other outcome of the order's market: "" for none, false while it cannot
// be known, to be asked again.
func (w *paperWatch) otherOf(ctx context.Context, o domain.PlacedOrder) (domain.TokenID, bool) {
	if o.MarketID == "" || w.s.d.Markets == nil {
		return "", true
	}

	m, err := w.s.d.Markets.GetMarket(ctx, o.MarketID)
	if errors.Is(err, domain.ErrNotFound) {
		return "", true
	}

	if err != nil {
		if ctx.Err() == nil {
			w.s.d.Logger.Warn(ctx, "Paper resting order's other outcome not known", "market_id", o.MarketID, logging.Err(err))
		}

		return "", false
	}

	tokens := m.TokenIDs()
	if len(tokens) != 2 || !slices.Contains(tokens, o.TokenID) {
		return "", true
	}

	if tokens[0] == o.TokenID {
		return tokens[1], true
	}

	return tokens[0], true
}

func (w *paperWatch) forward(ctx context.Context, sub ports.FeedSubscription) {
	for u := range sub.Updates() {
		select {
		case w.updates <- u:
		case <-ctx.Done():
			return
		}
	}
}

func (w *paperWatch) stop() {
	for _, ws := range w.subs {
		ws.sub.Close()
	}

	w.subs = nil
}

func (w *paperWatch) update(ctx context.Context, u domain.MarketUpdate) {
	switch e := u.(type) {
	case domain.TradeUpdate:
		if _, err := w.traded(ctx, e.Trade); err != nil && ctx.Err() == nil {
			w.s.d.Logger.Warn(ctx, "Paper resting orders not filled", "token_id", e.TokenID, logging.Err(err))
		}
	case domain.BookChanges:
		w.levels(e)
	}
}

// traded fills the resting paper orders a live trade reached, no more in all than it
// traded. First those it went through, the most eager first: a better price cleared their
// level. Then those at its price that its taker traded against, a sell for a resting buy
// and a buy for a resting sell, the nearest the front of the queue first: the trade uses
// up the shares ahead of each, and what it has left beyond them fills it. Paper orders
// are in no one's book, so one filled before another is ahead of it too. It says how much
// of the trade they took.
func (w *paperWatch) traded(ctx context.Context, t domain.Trade) (decimal.Decimal, error) {
	type hit struct {
		i    int
		past decimal.Decimal // how far the trade went through its price; zero at it
	}

	var hits []hit

	for i, o := range w.orders {
		price, side, ok := w.asOn(o, t)
		if !ok || o.Status != domain.OrderOpen {
			continue
		}

		past := price.Sub(o.Price)
		if o.Side == domain.SideBuy {
			past = past.Neg()
		}

		switch {
		case past.IsPositive():
			hits = append(hits, hit{i: i, past: past})
		case past.IsZero() && o.QueueAhead.Valid && side != o.Side:
			hits = append(hits, hit{i: i, past: decimal.Zero})
		}
	}

	slices.SortStableFunc(hits, func(a, b hit) int {
		oa, ob := w.orders[a.i], w.orders[b.i]

		return cmp.Or(b.past.Cmp(a.past), oa.QueueAhead.Decimal.Cmp(ob.QueueAhead.Decimal),
			oa.CreatedAt.Compare(ob.CreatedAt), cmp.Compare(oa.ID, ob.ID))
	})

	left := t.Size

	var errs []error

	for _, h := range hits {
		through := h.past.IsPositive()

		o, took, err := w.s.paperMatch(ctx, w.orders[h.i].ID, func(o domain.PlacedOrder) (decimal.NullDecimal, decimal.Decimal) {
			if through {
				return cleared(o.QueueAhead), left
			}

			// The trade met what is ahead first; what it has left beyond that fills it.
			ahead := o.QueueAhead.Decimal

			return decimal.NewNullDecimal(decimal.Max(ahead.Sub(t.Size), decimal.Zero)),
				decimal.Max(left.Sub(ahead), decimal.Zero)
		})
		if err != nil {
			errs = append(errs, err)
			continue
		}

		w.set(o)
		left = left.Sub(took)
	}

	return t.Size.Sub(left), errors.Join(errs...)
}

// cleared is what is ahead of an order once the market traded through its price: nothing.
func cleared(ahead decimal.NullDecimal) decimal.NullDecimal {
	if !ahead.Valid {
		return ahead
	}

	return decimal.NewNullDecimal(decimal.Zero)
}

// asOn is a trade as it was on an order's outcome: its price there, and its taker's side.
// Polymarket tells of a trade on one outcome only, its taker's; a trade on the other
// outcome of the market is one on this outcome at 1 less its price, its taker on the other
// side, as each outcome's book mirrors the other's.
func (w *paperWatch) asOn(o domain.PlacedOrder, t domain.Trade) (decimal.Decimal, domain.Side, bool) {
	switch {
	case t.TokenID == o.TokenID:
		return t.Price, t.Side, true
	case t.TokenID != "" && w.other[o.TokenID] == t.TokenID:
		return one.Sub(t.Price), opposite(t.Side), true
	default:
		return decimal.Zero, "", false
	}
}

func opposite(s domain.Side) domain.Side {
	switch s {
	case domain.SideBuy:
		return domain.SideSell
	case domain.SideSell:
		return domain.SideBuy
	default:
		return ""
	}
}

// levels notes the sizes the feed gives the levels resting paper orders wait at, where
// under what is ahead of an order: some of those left. Each counts once it settled.
func (w *paperWatch) levels(e domain.BookChanges) {
	now := w.s.d.Now()

	for _, c := range e.Changes {
		for _, i := range w.at[c.TokenID] {
			o := w.orders[i]
			if o.Status != domain.OrderOpen || !o.QueueAhead.Valid || o.Side != c.Side || !o.Price.Equal(c.Price) ||
				!c.Size.LessThan(o.QueueAhead.Decimal) {
				continue
			}

			// A size no less than one already waiting adds nothing: that one counts first.
			seen := w.seen[o.ID]
			if slices.ContainsFunc(seen, func(s sighting) bool { return !c.Size.LessThan(s.size) }) {
				continue
			}

			w.seen[o.ID] = append(seen, sighting{size: c.Size, at: now})
		}
	}
}

// settle cuts what is ahead of each order to the least size seen at its level, once that
// size has waited levelSettle: what is ahead of an order is never more than all that
// rests at its price.
func (w *paperWatch) settle(ctx context.Context) {
	now := w.s.d.Now()

	for id, seen := range w.seen {
		var (
			least decimal.NullDecimal
			later []sighting
		)

		for _, s := range seen {
			switch {
			case now.Sub(s.at) < levelSettle:
				later = append(later, s)
			case !least.Valid || s.size.LessThan(least.Decimal):
				least = decimal.NewNullDecimal(s.size)
			}
		}

		if len(later) == 0 {
			delete(w.seen, id)
		} else {
			w.seen[id] = later
		}

		if !least.Valid {
			continue
		}

		o, _, err := w.s.paperMatch(ctx, id, func(o domain.PlacedOrder) (decimal.NullDecimal, decimal.Decimal) {
			if o.QueueAhead.Valid && least.Decimal.LessThan(o.QueueAhead.Decimal) {
				return least, decimal.Zero
			}

			return o.QueueAhead, decimal.Zero
		})
		if err != nil {
			if ctx.Err() == nil {
				w.s.d.Logger.Warn(ctx, "Paper resting order's queue not kept", "order_id", id, logging.Err(err))
			}

			continue
		}

		w.set(o)
	}
}
