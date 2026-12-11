package code_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/code"
)

// history answers with its points, keeping what it was asked.
type history struct {
	asked  []ports.PriceHistoryFilter
	points []domain.PricePoint
	err    error
}

func (h *history) PriceHistory(_ context.Context, f ports.PriceHistoryFilter) (ports.Page[domain.PricePoint], error) {
	h.asked = append(h.asked, f)
	return ports.Page[domain.PricePoint]{Items: h.points}, h.err
}

// historyHost is a host whose price history is h, at the time at.
func historyHost(t *testing.T, h *history) ports.CodeHost {
	t.Helper()

	r := &runner{}
	s := code.New(compiler{}, r, code.Data{History: h}).WithClock(func() time.Time { return at })

	_, err := s.Call(context.Background(), ports.CodeCall{Owner: "alice", Source: "src", Export: "run"})
	require.NoError(t, err)

	return r.job.Host
}

func TestPriceHistory(t *testing.T) {
	t.Parallel()

	point := func(minutes int, price string) domain.PricePoint {
		return domain.PricePoint{At: at.Add(time.Duration(minutes) * time.Minute), Price: decimal.RequireFromString(price)}
	}

	t.Run("points oldest first, prices exact", func(t *testing.T) {
		t.Parallel()

		h := &history{points: []domain.PricePoint{point(-1, "0.4250"), point(-3, "0.41"), point(-2, "0.02")}}

		answer, err := ask(t, historyHost(t, h), "priceHistory.get", `{"tokenId":" t1 ","window":"6h"}`)
		require.NoError(t, err)
		assert.JSONEq(t, `[
			{"at":"2026-10-15T11:57:00Z","price":"0.41"},
			{"at":"2026-10-15T11:58:00Z","price":"0.02"},
			{"at":"2026-10-15T11:59:00Z","price":"0.425"}
		]`, answer)

		assert.Equal(t, []ports.PriceHistoryFilter{{TokenID: "t1", Since: at.Add(-6 * time.Hour), Bucket: time.Minute}}, h.asked,
			"6 hours back from now, a minute apart")
	})

	t.Run("windows", func(t *testing.T) {
		t.Parallel()

		for args, want := range map[string]ports.PriceHistoryFilter{
			`{"tokenId":"t1"}`:                {TokenID: "t1", Since: at.Add(-24 * time.Hour), Bucket: 172 * time.Second},
			`{"tokenId":"t1","window":"1h"}`:  {TokenID: "t1", Since: at.Add(-time.Hour), Bucket: time.Minute},
			`{"tokenId":"t1","window":"1w"}`:  {TokenID: "t1", Since: at.Add(-7 * 24 * time.Hour), Bucket: 1209 * time.Second},
			`{"tokenId":"t1","window":"1m"}`:  {TokenID: "t1", Since: at.Add(-30 * 24 * time.Hour), Bucket: 5184 * time.Second},
			`{"tokenId":"t1","window":"max"}`: {TokenID: "t1"},
		} {
			h := &history{}

			_, err := ask(t, historyHost(t, h), "priceHistory.get", args)
			require.NoError(t, err, args)
			assert.Equal(t, []ports.PriceHistoryFilter{want}, h.asked, args)
		}
	})

	t.Run("a start and an end", func(t *testing.T) {
		t.Parallel()

		h := &history{}
		host := historyHost(t, h)

		_, err := ask(t, host, "priceHistory.get", `{"tokenId":"t1","start":"2026-10-01T00:00:00Z","end":"2026-10-11T00:00:00Z"}`)
		require.NoError(t, err)

		_, err = ask(t, host, "priceHistory.get", `{"tokenId":"t1","start":"2026-10-15T10:00:00+02:00"}`)
		require.NoError(t, err)

		assert.Equal(t, []ports.PriceHistoryFilter{
			{
				TokenID: "t1", Since: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), Until: time.Date(2026, 10, 11, 0, 0, 0, 0, time.UTC),
				Bucket: 1728 * time.Second,
			},
			{TokenID: "t1", Since: time.Date(2026, 10, 15, 8, 0, 0, 0, time.UTC), Bucket: time.Minute}, // until now
		}, normalized(h.asked))
	})

	t.Run("what it refuses", func(t *testing.T) {
		t.Parallel()

		h := &history{}
		host := historyHost(t, h)

		for args, want := range map[string]string{
			`{"window":"1d"}`:                "give an outcome's token ID",
			`{"tokenId":"t1","window":"2d"}`: `window must be 1h, 6h, 1d, 1w, 1m or max, not "2d"`,
			`{"tokenId":"t1","window":"1d","start":"2026-10-14T00:00:00Z"}`: "give a window or a start, not both",
			`{"tokenId":"t1","end":"2026-10-14T00:00:00Z"}`:                 "give a start with an end",
			`{"tokenId":"t1","start":"2026-10-16T00:00:00Z"}`:               "start, 2026-10-16T00:00:00Z, must come before end, 2026-10-15T12:00:00Z",
			`{"tokenId":"t1","start":"2026-09-01T00:00:00Z","end":"2026-10-02T00:00:00Z"}`: "give a start and an end at most 30 days apart; " +
				"the window max gives the whole history",
			`{"tokenId":"t1","start":"yesterday"}`: "these are not the arguments it takes",
		} {
			_, err := ask(t, host, "priceHistory.get", args)
			require.EqualError(t, err, "priceHistory.get: "+want, args)
		}

		assert.Empty(t, h.asked, "none of them asked Polymarket")
	})

	t.Run("the reader failing fails the request", func(t *testing.T) {
		t.Parallel()

		_, err := ask(t, historyHost(t, &history{err: errors.New("polymarket: 503")}), "priceHistory.get", `{"tokenId":"t1"}`)
		require.EqualError(t, err, "priceHistory.get: polymarket: 503")
	})

	t.Run("an empty history is an empty list", func(t *testing.T) {
		t.Parallel()

		answer, err := ask(t, historyHost(t, &history{}), "priceHistory.get", `{"tokenId":"t1"}`)
		require.NoError(t, err)
		assert.JSONEq(t, `[]`, answer)
	})
}

// normalized has the filters' times in UTC, as compared.
func normalized(fs []ports.PriceHistoryFilter) []ports.PriceHistoryFilter {
	out := make([]ports.PriceHistoryFilter, len(fs))
	for i, f := range fs {
		f.Since, f.Until = utc(f.Since), utc(f.Until)
		out[i] = f
	}

	return out
}

func utc(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}

	return t.UTC()
}
