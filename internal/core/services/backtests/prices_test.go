package backtests

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/trading"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// Polymarket stamps each price at the start of its bucket, and does not say whether it is
// the price then or one from the bucket. A backtest takes each as known only once its bucket
// ended: it may lag by a bucket, and never sees a price early.

// stamped is a price history of fixed points, as Polymarket gives them: those in the window
// asked for, the oldest first.
type stamped struct{ points []domain.PricePoint }

func (r stamped) PriceHistory(_ context.Context, f ports.PriceHistoryFilter) (ports.Page[domain.PricePoint], error) {
	out := []domain.PricePoint{}

	for _, pt := range r.points {
		if (f.Since.IsZero() || !pt.At.Before(f.Since)) && (f.Until.IsZero() || pt.At.Before(f.Until)) {
			out = append(out, pt)
		}
	}

	return ports.Page[domain.PricePoint]{Items: out}, nil
}

func TestPricesAreKnownOnceTheirBucketEnded(t *testing.T) {
	ctx := context.Background()
	ten := june1.Add(10 * time.Hour)
	grain := 5 * time.Minute

	prices := NewPrices(stamped{points: []domain.PricePoint{
		{At: ten.Add(-grain), Price: d("0.40"), Bucket: grain},
		{At: ten, Price: d("0.50"), Bucket: grain},
		// A point of a wider bucket than the grain counts from its own bucket's end.
		{At: ten.Add(grain), Price: d("0.60"), Bucket: 30 * time.Minute},
	}}, func() time.Time { return now })

	for _, tc := range []struct {
		name string
		at   time.Time
		want string // "" for none
	}{
		{"before any bucket ended", ten.Add(-time.Second), ""},
		{"at a point's stamp, its bucket only begun", ten, "0.40"},
		{"a second before its bucket ends", ten.Add(grain - time.Second), "0.40"},
		{"as its bucket ends", ten.Add(grain), "0.50"},
		{"a grain after a wider bucket began", ten.Add(2 * grain), "0.50"},
		{"as the wider bucket ends", ten.Add(grain + 30*time.Minute), "0.60"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pt, ok, err := prices.At(ctx, "yes", grain, tc.at)
			require.NoError(t, err)

			if tc.want == "" {
				assert.False(t, ok, "got %s", pt.Price)
				return
			}

			require.True(t, ok)
			assert.True(t, d(tc.want).Equal(pt.Price), "got %s", pt.Price)
		})
	}

	t.Run("a window holds the points that came to be known in it", func(t *testing.T) {
		points, err := prices.Window(ctx, "yes", grain, ten, ten.Add(30*time.Minute))
		require.NoError(t, err)

		// 0.40, stamped before the window, was known as it began. 0.60 is known only after it.
		require.Len(t, points, 2)
		assert.Equal(t, ten.Add(-grain), points[0].At, "at its stamp, as Polymarket gave it")
		assert.Equal(t, ten, points[1].At)
	})
}

func TestRestingOrdersFillOnlyFromPricesKnownThen(t *testing.T) {
	w := newWorld(t)
	w.market.archiveOff = true

	// 0.45 until six, then 0.37: a bid at 0.40 is reached by 0.37 plus the 2¢ spread. The
	// point stamped six is known only once its 5-minute bucket ended.
	six := june1.Add(6 * time.Hour)
	w.market.price = func(_ domain.TokenID, at time.Time) decimal.Decimal {
		if at.Before(six) {
			return d("0.45")
		}

		return d("0.37")
	}

	rest := domain.NodeSpec{ID: "rest", Type: trading.PlaceOrderType, Params: map[string]any{
		"from": trading.FromSettings, "tokenId": "yes", "side": "buy", "price": "0.40", "shares": "20", "type": "GTC",
	}}
	filled := domain.NodeSpec{ID: "filled", Type: triggers.OrderActivityType, Params: map[string]any{"events": []any{"filled"}}}

	wf := chain(daily(), rest)
	wf.Nodes = append(wf.Nodes, filled, domain.NodeSpec{ID: "log", Type: "output.log"})
	wf.Connections = append(wf.Connections, domain.Connection{From: "filled", FromPort: engine.DefaultPort, To: "log", ToPort: engine.DefaultPort})

	b := w.backtest(t, wf, june1, june1.Add(12*time.Hour))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)
	require.Equal(t, 5*time.Minute, b.Summary.Grain)

	runs := w.runs.all()
	require.Len(t, runs, 2, "the schedule's run, and Order activity's on the fill")
	assert.Equal(t, six.Add(5*time.Minute), runs[1].StartedAt, "filled as the bucket stamped six ended, not at six")

	require.Len(t, runs[1].Test.Account.Orders, 1)
	o := runs[1].Test.Account.Orders[0]
	require.Len(t, o.Fills, 1)
	assert.Equal(t, six.Add(5*time.Minute), o.Fills[0].At)
	assert.True(t, d("0.40").Equal(o.Fills[0].Price), "at its own price, %s", o.Fills[0].Price)
}

func TestReadsAsOfTheClockUseTheLastKnownPrice(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.market.archiveOff = true

	// 0.40 until two, then 0.60. The backtest's grain is 5 minutes.
	two := june1.Add(2 * time.Hour)
	w.market.price = func(_ domain.TokenID, at time.Time) decimal.Decimal {
		if at.Before(two) {
			return d("0.40")
		}

		return d("0.60")
	}

	t.Run("equity", func(t *testing.T) {
		s := w.simAt(t, june1)
		sctx := ports.WithUser(ports.WithClock(ctx, s.clock), "u1")

		_, err := s.sb.Trading().Place(sctx, domain.OrderRequest{
			WorkflowID: "wf", OwnerID: "u1", TokenID: "yes", Side: domain.SideBuy, Type: domain.OrderFOK, Price: d("0.50"), Shares: d("10"),
		})
		require.NoError(t, err)

		cash, equity := s.worthAt(sctx, two)
		require.True(t, d("995.8").Equal(cash), "10 shares bought at 0.42, %s", cash)
		assert.True(t, d("999.8").Equal(equity), "at two, its holding at 0.40: the point stamped two is not known yet, %s", equity)

		_, equity = s.worthAt(sctx, two.Add(5*time.Minute-time.Second))
		assert.True(t, d("999.8").Equal(equity), "nor a second before its bucket ends, %s", equity)

		_, equity = s.worthAt(sctx, two.Add(5*time.Minute))
		assert.True(t, d("1001.8").Equal(equity), "at 0.60 once it ended, %s", equity)
	})

	t.Run("markets, books and fills", func(t *testing.T) {
		for _, tc := range []struct {
			at       time.Time
			price    string
			bid, ask string
		}{
			{two, "0.40", "0.38", "0.42"},
			{two.Add(5 * time.Minute), "0.60", "0.58", "0.62"},
		} {
			s := w.simAt(t, tc.at)
			p := &past{s: s}

			m, err := p.GetMarket(ctx, "m1")
			require.NoError(t, err)
			assert.True(t, d(tc.price).Equal(m.Outcomes[0].Price), "at %s: %s", tc.at, m.Outcomes[0].Price)

			books, err := p.OrderBooks(ctx, "yes")
			require.NoError(t, err)
			require.Len(t, books, 1)
			assert.True(t, d(tc.bid).Equal(books[0].Bids[0].Price), "at %s: %s", tc.at, books[0].Bids[0].Price)
			assert.True(t, d(tc.ask).Equal(books[0].Asks[0].Price), "at %s: %s", tc.at, books[0].Asks[0].Price)

			fills, status, _, err := (&market{s: s}).Take(ctx, domain.PlacedOrder{OrderRequest: domain.OrderRequest{
				TokenID: "yes", Side: domain.SideBuy, Type: domain.OrderFOK, Price: d("0.70"), Shares: d("10"),
			}, CreatedAt: tc.at}, domain.FeeSchedule{})
			require.NoError(t, err)
			require.Equal(t, domain.OrderFilled, status)
			assert.True(t, d(tc.ask).Equal(fills[0].Price), "at %s: %s", tc.at, fills[0].Price)
		}
	})
}

func TestPastPriceHistoryHidesTheUnfinishedBucket(t *testing.T) {
	ctx := context.Background()
	ten := june1.Add(10 * time.Hour)

	minutes := func(bucket time.Duration, back ...time.Duration) []domain.PricePoint {
		var out []domain.PricePoint
		for _, b := range back {
			out = append(out, domain.PricePoint{At: ten.Add(-b), Price: d("0.40"), Bucket: bucket})
		}

		return out
	}

	for _, tc := range []struct {
		name   string
		points []domain.PricePoint
		clock  time.Time
		bucket time.Duration // asked for
		want   []time.Time
	}{
		{
			name:   "by each point's own bucket",
			points: minutes(time.Minute, 2*time.Minute, time.Minute, 0),
			clock:  ten.Add(30 * time.Second),
			bucket: time.Hour, // a point's own bucket wins over the one asked for
			want:   []time.Time{ten.Add(-2 * time.Minute), ten.Add(-time.Minute)},
		},
		{
			name:   "a wider bucket of its own hides it for longer",
			points: minutes(30*time.Minute, time.Hour, 30*time.Minute),
			clock:  ten.Add(-time.Second),
			bucket: time.Minute,
			want:   []time.Time{ten.Add(-time.Hour)},
		},
		{
			name:   "by the bucket asked for, when a point does not say",
			points: minutes(0, 10*time.Minute, 5*time.Minute, 0),
			clock:  ten,
			bucket: 5 * time.Minute,
			want:   []time.Time{ten.Add(-10 * time.Minute), ten.Add(-5 * time.Minute)},
		},
		{
			name:   "by the backtest's grain, when neither says",
			points: minutes(0, 10*time.Minute, 4*time.Minute, time.Minute),
			clock:  ten,
			want:   []time.Time{ten.Add(-10 * time.Minute)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.svc.deps.History = stamped{points: tc.points}

			s := w.simAt(t, tc.clock)
			require.Equal(t, 5*time.Minute, s.grain)

			page, err := (&past{s: s}).PriceHistory(ctx, ports.PriceHistoryFilter{TokenID: "yes", Since: june1, Bucket: tc.bucket})
			require.NoError(t, err)

			var got []time.Time
			for _, pt := range page.Items {
				got = append(got, pt.At)
			}

			assert.Equal(t, tc.want, got, "the points known at the clock, at their own stamps")
		})
	}
}
