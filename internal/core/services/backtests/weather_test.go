package backtests

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/weather"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/testruns"
)

// pastSky answers as Open-Meteo's earlier runs and the stations' archives would, counting
// what it is asked. A run's forecast of an hour is n×1000 plus the hour of the day, n how
// many days before the hour it was made: a value says which run it came from.
type pastSky struct {
	mu      sync.Mutex
	runs    []ports.PreviousRunsQuery
	spans   [][2]time.Time
	none    map[string]bool // models with no run kept at all
	missing map[string]int  // models with no run kept that many days before
	reports []ports.Observation
	// archived is where the archive's reports end and aviationweather.gov's begin.
	archived time.Time
}

func (p *pastSky) PreviousRuns(_ context.Context, q ports.PreviousRunsQuery) (ports.PreviousRuns, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.runs = append(p.runs, q)

	zone := q.Zone
	if zone == "" {
		zone = "America/New_York" // the place's own
	}

	loc, err := time.LoadLocation(zone)
	if err != nil {
		return ports.PreviousRuns{}, err
	}

	from, _ := time.ParseInLocation(time.DateOnly, q.From, loc)
	to, _ := time.ParseInLocation(time.DateOnly, q.To, loc)

	r := ports.PreviousRuns{Latitude: q.Latitude, Longitude: q.Longitude, Zone: zone, Temps: map[string][][]*float64{}}
	for h := from; h.Before(to.AddDate(0, 0, 1)); h = h.Add(time.Hour) {
		r.Hours = append(r.Hours, h.UTC())
	}

	for _, m := range q.Models {
		byDays := make([][]*float64, ports.MaxDaysBefore+1)

		for n := range byDays {
			byDays[n] = make([]*float64, len(r.Hours))

			if p.none[m] || (p.missing != nil && p.missing[m] == n && n > 0) {
				continue
			}

			for i, h := range r.Hours {
				v := float64(n*1000 + h.In(loc).Hour())
				byDays[n][i] = &v
			}
		}

		r.Temps[m] = byDays
	}

	return r, nil
}

func (p *pastSky) PastReports(_ context.Context, station string, since, until time.Time) (ports.PastReports, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.spans = append(p.spans, [2]time.Time{since, until})

	out := ports.PastReports{Archive: since.Before(p.archived)}

	for _, o := range p.reports {
		if o.Station == station && !o.ObservedAt.Before(since) && o.ObservedAt.Before(until) {
			out.Reports = append(out.Reports, o)
		}
	}

	return out, nil
}

func (p *pastSky) asked() (int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()

	return len(p.runs), len(p.spans)
}

// liveSky is the weather as it is now: a backtest must never read it.
type liveSky struct {
	mu    sync.Mutex
	calls int
	obs   []ports.Observation
}

func (l *liveSky) Forecast(context.Context, ports.ForecastQuery) (ports.Forecast, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.calls++

	return ports.Forecast{}, nil
}

func (l *liveSky) Observations(context.Context, string, int) ([]ports.Observation, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.calls++

	return l.obs, nil
}

var nyc = func() *time.Location {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}

	return loc
}()

// threeModels are the forecast node's own, by Open-Meteo's names.
var threeModels = []string{"gfs_seamless", "ecmwf_ifs025", "icon_seamless"}

func nycForecast(days int) ports.ForecastQuery {
	return ports.ForecastQuery{
		Latitude: 40.7795, Longitude: -73.8803, Models: threeModels, Days: days, Hourly: true, Zone: "America/New_York",
		Fahrenheit: true,
	}
}

func val(t *testing.T, v *float64) float64 {
	t.Helper()
	require.NotNil(t, v)

	return *v
}

func TestForecastAsIssuedThen(t *testing.T) {
	ctx := context.Background()
	// 06:00 in New York, 11:00 UTC.
	at := time.Date(2026, 5, 20, 6, 0, 0, 0, nyc)

	t.Run("each hour from the newest run out by then, the days' highs and lows of their hours", func(t *testing.T) {
		sky := &pastSky{}
		w := NewWeather(sky, func() time.Time { return now })

		f, notes, err := w.forecastAt(ctx, nycForecast(2), at)
		require.NoError(t, err)

		require.Len(t, sky.runs, 1)
		assert.Equal(t, "2026-05-19", sky.runs[0].From, "a day either side of the days asked for")
		assert.Equal(t, "2026-05-22", sky.runs[0].To)
		assert.Equal(t, "America/New_York", f.Zone)

		// Out by 06:00 means made 16 hours before: today's hours to 14:00 were the day
		// before's forecast, those after the forecast of two days before.
		require.Len(t, f.Daily, 2)
		assert.Equal(t, "2026-05-20", f.Daily[0].Date, "today in the city")
		assert.InDelta(t, 2023, val(t, f.Daily[0].High["gfs_seamless"]), 0, "23:00 of the run two days before")
		assert.InDelta(t, 1000, val(t, f.Daily[0].Low["gfs_seamless"]), 0, "midnight of the day before's")
		assert.Equal(t, "2026-05-21", f.Daily[1].Date)
		assert.InDelta(t, 3023, val(t, f.Daily[1].High["icon_seamless"]), 0)
		assert.InDelta(t, 2000, val(t, f.Daily[1].Low["icon_seamless"]), 0)

		require.Len(t, f.Hourly, 48, "the hours of the two days")
		assert.Equal(t, "2026-05-20T00:00", f.Hourly[0].Time, "local")
		assert.Equal(t, "2026-05-20T14:00", f.Hourly[14].Time)
		assert.InDelta(t, 1014, val(t, f.Hourly[14].Temp["ecmwf_ifs025"]), 0)
		assert.InDelta(t, 2015, val(t, f.Hourly[15].Temp["ecmwf_ifs025"]), 0)

		assert.Equal(t, []string{noteRuns}, notes)
	})

	t.Run("no forecast made after then is seen", func(t *testing.T) {
		w := NewWeather(&pastSky{}, func() time.Time { return now })

		for _, clock := range []time.Time{at, at.Add(5 * time.Hour), at.Add(17*time.Hour + 30*time.Minute), at.Add(3 * day)} {
			f, _, err := w.forecastAt(ctx, nycForecast(6), clock)
			require.NoError(t, err)

			for _, h := range f.Hourly {
				hour, err := time.ParseInLocation("2006-01-02T15:04", h.Time, nyc)
				require.NoError(t, err)

				for _, m := range threeModels {
					v := h.Temp[m]
					if v == nil {
						continue
					}

					made := time.Duration(int(*v)/1000) * day
					assert.False(t, hour.Add(-made).Add(runOut).After(clock),
						"at %s, %s's %s came from a run made %s before it, not out yet", clock, m, h.Time, made)
				}
			}
		}
	})

	t.Run("days past what Open-Meteo keeps read empty, flagged", func(t *testing.T) {
		w := NewWeather(&pastSky{}, func() time.Time { return now })

		f, notes, err := w.forecastAt(ctx, nycForecast(8), at)
		require.NoError(t, err)
		require.Len(t, f.Daily, 8)

		for i := range 6 {
			assert.NotNil(t, f.Daily[i].High["gfs_seamless"], "today and the 5 after")
		}

		assert.Nil(t, f.Daily[6].High["gfs_seamless"], "the 6th, before 15:00, has hours not kept")
		assert.Nil(t, f.Daily[7].Low["gfs_seamless"])
		assert.Contains(t, notes, noteReach)
	})

	t.Run("a run not kept that many days before: an older one, flagged", func(t *testing.T) {
		w := NewWeather(&pastSky{missing: map[string]int{"gfs_seamless": 1}}, func() time.Time { return now })

		f, notes, err := w.forecastAt(ctx, nycForecast(1), at)
		require.NoError(t, err)
		assert.InDelta(t, 2000, val(t, f.Daily[0].Low["gfs_seamless"]), 0, "the run before")
		assert.InDelta(t, 1000, val(t, f.Daily[0].Low["ecmwf_ifs025"]), 0, "the others as they were")
		assert.Contains(t, notes, noteOlder)
	})

	t.Run("a model with no run kept reads empty, flagged", func(t *testing.T) {
		w := NewWeather(&pastSky{none: map[string]bool{"icon_seamless": true}}, func() time.Time { return now })

		f, notes, err := w.forecastAt(ctx, nycForecast(1), at)
		require.NoError(t, err)
		assert.Nil(t, f.Daily[0].High["icon_seamless"])
		assert.Nil(t, f.Hourly[0].Temp["icon_seamless"])
		assert.NotNil(t, f.Daily[0].High["gfs_seamless"])
		assert.Contains(t, notes, "Open-Meteo kept no run of icon_seamless for some hours: its high and low of those days read empty.")
	})

	t.Run("refused when Open-Meteo kept nothing of then", func(t *testing.T) {
		none := map[string]bool{}
		for _, m := range threeModels {
			none[m] = true
		}

		_, _, err := NewWeather(&pastSky{none: none}, func() time.Time { return now }).forecastAt(ctx, nycForecast(3), at)
		require.ErrorIs(t, err, testruns.ErrNotInBacktest)
		assert.ErrorContains(t, err, "kept no run of gfs_seamless, ecmwf_ifs025, icon_seamless")
		assert.True(t, engine.IsFinal(err), "no use trying again")
	})

	t.Run("a place by hand, in its own zone", func(t *testing.T) {
		sky := &pastSky{}
		q := nycForecast(1)
		q.Zone = ""

		f, _, err := NewWeather(sky, func() time.Time { return now }).forecastAt(ctx, q, at)
		require.NoError(t, err)
		assert.Equal(t, "America/New_York", f.Zone, "as Open-Meteo says")
		assert.Equal(t, "2026-05-20", f.Daily[0].Date)
		assert.Empty(t, sky.runs[0].Zone)
	})
}

func TestForecastsAreSharedAcrossBacktests(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 5, 20, 6, 0, 0, 0, nyc)

	t.Run("read once a day for every backtest", func(t *testing.T) {
		sky := &pastSky{}
		w := NewWeather(sky, func() time.Time { return now })

		for _, clock := range []time.Time{at, at.Add(time.Hour), at.Add(6 * time.Hour)} {
			_, _, err := w.forecastAt(ctx, nycForecast(3), clock)
			require.NoError(t, err)
		}

		runs, _ := sky.asked()
		assert.Equal(t, 1, runs, "the same day's, kept")

		_, _, err := w.forecastAt(ctx, nycForecast(3), at.Add(day))
		require.NoError(t, err)

		runs, _ = sky.asked()
		assert.Equal(t, 2, runs, "the next day's, read")
	})

	t.Run("an answer read before then is read again", func(t *testing.T) {
		sky := &pastSky{}
		read := at.Add(-time.Hour)
		w := NewWeather(sky, func() time.Time { return read })

		_, _, err := w.forecastAt(ctx, nycForecast(3), at.Add(-2*time.Hour))
		require.NoError(t, err)

		_, _, err = w.forecastAt(ctx, nycForecast(3), at)
		require.NoError(t, err)

		runs, _ := sky.asked()
		assert.Equal(t, 2, runs, "read an hour before then, it may lack what was out by then")
	})
}

// denver are Denver's routine reports from 7 to 9 December 2026, UTC, as
// aviationweather.gov gave them (trimmed): the high of the 8th, Denver's day, came at 19:53
// and 20:53 UTC in tenths, T00331111, 3.3 °C.
func denver() []ports.Observation {
	report := func(t time.Time, tempC float64, routine bool) ports.Observation {
		return ports.Observation{Station: "KDEN", Name: "Denver Intl, CO, US", ObservedAt: t, Routine: routine, TempC: &tempC,
			ReceivedAt: t.Add(3*time.Minute + 30*time.Second), Raw: "METAR KDEN"}
	}

	temps := []float64{
		-3.3, -2.8, -3.9, -3.3, -4.4, -4.4, -5.0, // 7 December, 17:53 to 23:53
		-3.3, -2.8, -3.3, -2.8, -3.9, -3.9, -3.9, -5.0, -5.6, -5.6, -4.4, -8.3, -10.0, -8.9, -6.1, -3.9, -1.7, 1.1,
		2.8, 3.3, 3.3, 2.8, 1.1, -2.8, // 8 December, 00:53 to 23:53
		-1.1, -2.8, -3.3, -2.2, // 9 December, 00:53 to 03:53
	}

	var out []ports.Observation

	for i, c := range temps {
		out = append(out, report(time.Date(2026, 12, 7, 17+i, 53, 0, 0, time.UTC), c, true))
	}

	// A special report, warmer, that the markets do not count.
	out = append(out, report(time.Date(2026, 12, 8, 20, 10, 0, 0, time.UTC), 4.4, false))

	// 03:53's came in at 04:20, and a special one at 03:55 in 3½ minutes.
	out[len(temps)-1].ReceivedAt = time.Date(2026, 12, 9, 4, 20, 0, 0, time.UTC)

	return append(out, report(time.Date(2026, 12, 9, 3, 55, 0, 0, time.UTC), -2.0, false))
}

func TestReportsUpToThen(t *testing.T) {
	ctx := context.Background()
	// 21:00 in Denver on 8 December, 04:00 UTC on the 9th.
	at := time.Date(2026, 12, 9, 4, 0, 0, 0, time.UTC)
	recent := func() time.Time { return time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC) }

	t.Run("those out by then, the latest first", func(t *testing.T) {
		sky := &pastSky{reports: denver()}

		obs, notes, err := NewWeather(sky, recent).reportsAt(ctx, "KDEN", 30, at)
		require.NoError(t, err)
		require.NotEmpty(t, obs)

		assert.Equal(t, time.Date(2026, 12, 9, 2, 53, 0, 0, time.UTC), obs[0].ObservedAt,
			"03:53's came in at 04:20, and 03:55's is taken as out 10 minutes after")

		for _, o := range obs {
			assert.False(t, o.ObservedAt.After(at))
			assert.False(t, outAt(o).After(at), "out by then")
		}

		assert.True(t, slices.IsSortedFunc(obs, func(a, b ports.Observation) int { return b.ObservedAt.Compare(a.ObservedAt) }))
		assert.Empty(t, notes, "hourly, from aviationweather.gov")

		_, spans := sky.asked()
		assert.Equal(t, 3, spans, "the three UTC days the 30 hours cover, a day at a time")
	})

	t.Run("days long past are read a week at a time, from the archive, flagged", func(t *testing.T) {
		sky := &pastSky{reports: denver(), archived: at.Add(30 * day)}
		w := NewWeather(sky, func() time.Time { return at.Add(60 * day) })

		_, notes, err := w.reportsAt(ctx, "KDEN", 30, at)
		require.NoError(t, err)
		assert.Contains(t, notes, noteArchive)

		_, spans := sky.asked()
		require.Equal(t, 1, spans, "one week holds the three days")
		assert.Equal(t, 7*day, sky.spans[0][1].Sub(sky.spans[0][0]))

		_, _, err = w.reportsAt(ctx, "KDEN", 30, at.Add(12*time.Hour))
		require.NoError(t, err)

		_, again := sky.asked()
		assert.Equal(t, spans, again, "kept for every backtest")
	})

	t.Run("a station's gap is flagged", func(t *testing.T) {
		sky := &pastSky{reports: slices.DeleteFunc(denver(), func(o ports.Observation) bool {
			h := o.ObservedAt.Hour()
			return o.ObservedAt.Day() == 8 && h >= 12 && h <= 14
		})}

		_, notes, err := NewWeather(sky, recent).reportsAt(ctx, "KDEN", 30, at)
		require.NoError(t, err)
		assert.Contains(t, notes, "Station KDEN had more than 2 hours between routine reports in the 30 hours before a "+
			"reading: its high and low come from the reports there were.")
	})
}

// airportItem is what an airport node put on its item, run at a time.
func airportItem(t *testing.T, node engine.Node, ctx context.Context) map[string]any {
	t.Helper()

	in := engine.Ports{}
	in.Add(engine.DefaultPort, engine.Item{JSON: map[string]any{}})

	out, err := node.Run(ctx, engine.RunContext{Params: engine.LiteralParams(node.Type(), map[string]any{"city": "Denver"})}, in)
	require.NoError(t, err)
	require.Len(t, out[engine.DefaultPort], 1, "%v", out)

	return out[engine.DefaultPort][0].JSON["airport"].(map[string]any)
}

func TestTheWholeDegreeHighIsAsLive(t *testing.T) {
	// 21:00 in Denver on 8 December, 04:00 UTC on the 9th.
	at := time.Date(2026, 12, 9, 4, 0, 0, 0, time.UTC)

	// Live then: aviationweather.gov's reports of the last 30 hours, out by then.
	reports := denver()
	var then []ports.Observation

	for _, o := range reports {
		if !outAt(o).After(at) {
			then = append(then, o)
		}
	}

	live := airportItem(t, weather.NewAirport(&liveSky{obs: then}, func() time.Time { return at }), context.Background())

	// In a backtest, through the past.
	w := newWorld(t)
	w.svc.deps.Weather = NewWeather(&pastSky{reports: reports}, func() time.Time { return at.Add(3 * day) })
	s := w.simAt(t, at)

	node := weather.NewAirport(testruns.Weather{Real: &liveSky{}}, time.Now)
	ctx := ports.WithClock(ports.WithSandbox(context.Background(), s.sb), s.clock)
	past := airportItem(t, node, ctx)

	today := past["today"].(map[string]any)
	assert.Equal(t, "2026-12-08", today["date"])
	assert.InDelta(t, 3.3, today["highC"], 0, "the T-group's tenths, the SPECI's 4.4 left out")
	assert.Equal(t, 38, today["highWhole"], "3.3 °C is 37.94 °F, so 38; the body's 3 °C would be 37")
	assert.Equal(t, live["today"], past["today"], "as the node made it live then")
	assert.Equal(t, live["observedAt"], past["observedAt"])
}

// sample is a node's first item in a run, its JSON.
func sample(t *testing.T, e domain.Execution, node domain.NodeID) map[string]any {
	t.Helper()

	for _, r := range e.Runs {
		if r.NodeID != node {
			continue
		}

		require.Equal(t, domain.NodeRunSucceeded, r.Status, r.Error)
		require.NotEmpty(t, r.Samples[engine.DefaultPort])

		var j map[string]any
		require.NoError(t, json.Unmarshal(r.Samples[engine.DefaultPort][0].JSON, &j))

		return j
	}

	require.Failf(t, "no run", "node %s did not run", node)

	return nil
}

func TestBacktestReadsTheWeatherAsItWas(t *testing.T) {
	w := newWorld(t)

	at := june1.Add(10 * time.Hour) // 06:00 in New York, 04:00 in Denver
	sky := &pastSky{}

	for h := range 96 {
		tempC := 10 + float64(h%24)/10
		observed := at.Add(-48*time.Hour + time.Duration(h)*time.Hour - 17*time.Minute)
		sky.reports = append(sky.reports, ports.Observation{Station: "KDEN", ObservedAt: observed, Routine: true, TempC: &tempC})
	}

	w.svc.deps.Weather = NewWeather(sky, func() time.Time { return now })

	b := w.backtest(t, chain(daily(),
		domain.NodeSpec{ID: "reading", Type: weather.AirportType, Params: map[string]any{"city": "Denver"}},
		domain.NodeSpec{ID: "forecast", Type: weather.ForecastType, Params: map[string]any{"city": "NYC", "days": 2}},
	), at, at.Add(2*day))

	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)
	assert.Equal(t, 2, b.Summary.Runs)

	runs := w.runs.all()
	require.Len(t, runs, 2)

	reading := sample(t, runs[0], "reading")["airport"].(map[string]any)
	assert.Equal(t, at.Add(-17*time.Minute).UTC().Format(time.RFC3339), reading["observedAt"], "the latest out by then")

	forecast := sample(t, runs[0], "forecast")["forecast"].(map[string]any)
	daily := forecast["daily"].([]any)
	require.Len(t, daily, 2)
	assert.Equal(t, "2026-06-01", daily[0].(map[string]any)["date"])
	assert.InDelta(t, 2023, daily[0].(map[string]any)["highMean"], 0, "the highs of the runs out by then")

	assert.True(t, flagged(b.Summary, domain.FlagWeather, "forecast"), "an earlier run, flagged")
	assert.False(t, flagged(b.Summary, domain.FlagLive, ""), "nothing ran live")
	assert.Zero(t, w.sky.calls, "the weather as it is now was never read")
}

func TestWeatherNodesNeedNoBacktestSetting(t *testing.T) {
	for _, typ := range []engine.NodeType{weather.NewForecast(nil).Type(), weather.NewAirport(nil, nil).Type()} {
		assert.True(t, typ.LooksBack(), "%s reads the past itself", typ.Name)
	}
}
