package backtests

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/testruns"
	"github.com/lein3000zzz/polythought-go/internal/lru"
)

// What a backtest reads of the weather, as of its clock: forecasts as the models' runs
// issued them by then, from Open-Meteo's Previous Runs, and airports' reports up to then.
// Nothing out after the clock is seen.

const (
	// runOut is how long after a model's run starts it is surely out. Open-Meteo has a run
	// 1 to 10 hours after it starts, JMA's GSM the slowest, and an hour between a model's
	// steps is read between two runs, the later up to a step on: 6 hours for the coarsest.
	runOut = 16 * time.Hour
	// reportOut is how long after it was observed a report is taken as out, unless the
	// service says it came in later: aviationweather.gov gets most within 4 minutes.
	reportOut = 10 * time.Minute
	// settled is how long before it was read a kept answer is sure to hold what was out:
	// it answers for times up to then.
	settled = 15 * time.Minute
	// reportGap is how far apart routine reports may be before a backtest flags a gap: a
	// station reports hourly or half-hourly.
	reportGap = 2 * time.Hour
	// archiveBlock is how many days of a station's are read from the Iowa archive at once,
	// once they are all older than archiveAge.
	archiveBlock = 7
	archiveAge   = 32 * day

	runsKept = 128
	daysKept = 1000
)

// Weather is the weather as it was, read once and shared by every backtest: forecasts as
// the models' runs issued them, and stations' past reports.
type Weather struct {
	archive ports.WeatherArchive
	now     func() time.Time

	runs  *lru.Cache[string, keptRuns]
	days  *lru.Cache[dayKey, keptDay]
	group singleflight.Group
}

// keptRuns are Open-Meteo's runs for one ask, as read at a time.
type keptRuns struct {
	runs *modelRuns
	at   time.Time
}

// modelRuns are each model's forecasts of a place's hours, n days before each: temps[model][n][i]
// for hours[i], NaN where none.
type modelRuns struct {
	lat, lon float64
	zone     string
	loc      *time.Location
	hours    []time.Time
	temps    map[string][][]float64
}

type dayKey struct {
	station string
	day     int64 // days since 1970, UTC
}

// keptDay is a station's reports of a UTC day, as read at a time.
type keptDay struct {
	reports []ports.Observation
	archive bool
	at      time.Time
}

func NewWeather(archive ports.WeatherArchive, now func() time.Time) *Weather {
	if now == nil {
		now = time.Now
	}

	return &Weather{
		archive: archive, now: now,
		runs: lru.New[string, keptRuns](runsKept), days: lru.New[dayKey, keptDay](daysKept),
	}
}

// fresh says an answer read at at holds all that was out by t.
func fresh(at, t time.Time) bool {
	return !t.After(at.Add(-settled))
}

// Forecasts.

// forecastAt is the forecast q asks for as it was issued by t: each hour from the latest
// run Open-Meteo kept that was surely out by t, and each day's high and low made of its
// hours, in the place's time zone. It says what the backtest should know of it.
func (w *Weather) forecastAt(ctx context.Context, q ports.ForecastQuery, t time.Time) (ports.Forecast, []string, error) {
	days := max(q.Days, 1)
	ask := ports.PreviousRunsQuery{
		Latitude: q.Latitude, Longitude: q.Longitude, Models: q.Models, Zone: q.Zone, Fahrenheit: q.Fahrenheit,
	}

	// Its hours as late as a kept run could have forecast them by t.
	reach := t.Add(ports.MaxDaysBefore*day - runOut)

	// The days asked for, and one more each side: a day in the zone runs from its
	// midnight, which Open-Meteo, keeping one offset, may put an hour off.
	if q.Zone != "" {
		loc, err := time.LoadLocation(q.Zone)
		if err != nil {
			return ports.Forecast{}, nil, fmt.Errorf("%w: time zone %q: %w", domain.ErrInvalidInput, q.Zone, err)
		}

		today := dateIn(t, loc)
		ask.From = today.AddDate(0, 0, -1).Format(time.DateOnly)
		ask.To = minDate(today.AddDate(0, 0, days-1), dateIn(reach, loc)).AddDate(0, 0, 1).Format(time.DateOnly)
	} else {
		// The place's own zone, which Open-Meteo says: its today is the UTC day's, or one
		// either side.
		today := dateIn(t, time.UTC)
		ask.From = today.AddDate(0, 0, -2).Format(time.DateOnly)
		ask.To = minDate(today.AddDate(0, 0, days), dateIn(reach, time.UTC)).AddDate(0, 0, 2).Format(time.DateOnly)
	}

	r, err := w.runsFor(ctx, ask, t)
	if err != nil {
		return ports.Forecast{}, nil, err
	}

	f, notes, some := r.forecast(q, days, t)
	if some {
		return f, notes, nil
	}

	return ports.Forecast{}, nil, engine.Final(fmt.Errorf("%w: Open-Meteo kept no run of %s for this place from then: it keeps "+
		"most models' runs from January 2024, GFS's from March 2021", testruns.ErrNotInBacktest, strings.Join(q.Models, ", ")))
}

// What a forecast in a backtest says of itself.
const (
	noteRuns = "Forecasts were Open-Meteo's earlier runs: each hour as forecast a whole number of days before it, by " +
		"the latest run kept that started 16 hours before then at least. They may be up to a day older than the newest " +
		"forecast out then."
	noteOlder = "Open-Meteo kept no run of some hours at that many days before: those came from an older run still."
	noteReach = "Some days read empty: Open-Meteo keeps an hour's forecasts from 7 days before it at most, so a " +
		"backtest has today and the 5 days after, and the 6th from about 15:00 on."
	noteGap = "Open-Meteo kept no run of %s for some hours: its high and low of those days read empty."
)

// runsFor are the runs ask asks for, kept where an answer read late enough holds them.
func (w *Weather) runsFor(ctx context.Context, ask ports.PreviousRunsQuery, t time.Time) (*modelRuns, error) {
	key := strings.Join([]string{
		strconv.FormatFloat(ask.Latitude, 'f', 4, 64), strconv.FormatFloat(ask.Longitude, 'f', 4, 64),
		strings.Join(ask.Models, ","), ask.Zone, strconv.FormatBool(ask.Fahrenheit), ask.From, ask.To,
	}, "|")

	if k, ok := w.runs.Get(key); ok && fresh(k.at, t) {
		return k.runs, nil
	}

	v, err, _ := w.group.Do("runs|"+key, func() (any, error) {
		got, err := w.archive.PreviousRuns(ctx, ask)
		if err != nil {
			return nil, err
		}

		r, err := compact(got)
		if err != nil {
			return nil, err
		}

		w.runs.Put(key, keptRuns{runs: r, at: w.now()})

		return r, nil
	})
	if err != nil {
		return nil, err
	}

	return v.(*modelRuns), nil
}

// compact is Open-Meteo's runs, kept small: NaN where none.
func compact(p ports.PreviousRuns) (*modelRuns, error) {
	loc, err := time.LoadLocation(p.Zone)
	if err != nil {
		return nil, fmt.Errorf("open-meteo: time zone %q: %w", p.Zone, err)
	}

	r := &modelRuns{lat: p.Latitude, lon: p.Longitude, zone: p.Zone, loc: loc, hours: p.Hours, temps: map[string][][]float64{}}

	for m, byDays := range p.Temps {
		out := make([][]float64, ports.MaxDaysBefore+1)

		for n := range out {
			out[n] = make([]float64, len(p.Hours))

			for i := range out[n] {
				out[n][i] = math.NaN()

				if n < len(byDays) && i < len(byDays[n]) && byDays[n][i] != nil {
					out[n][i] = *byDays[n][i]
				}
			}
		}

		r.temps[m] = out
	}

	return r, nil
}

// daysBefore is how many whole days before an hour the run read for it at t must have
// forecast it, to have been out by t: hour - n days + runOut no later than t.
func daysBefore(hour, t time.Time) int {
	ahead := hour.Add(runOut).Sub(t)
	if ahead <= 0 {
		return 0
	}

	return int((ahead + day - 1) / day)
}

// at is a model's forecast of hours[i] as it was out by t: from the run n days before it,
// n the least that was out, or more where Open-Meteo kept none at that many. False for none.
func (r *modelRuns) at(model string, i int, t time.Time) (float64, int, bool) {
	byDays := r.temps[model]

	for n := daysBefore(r.hours[i], t); n <= ports.MaxDaysBefore && n < len(byDays); n++ {
		if v := byDays[n][i]; !math.IsNaN(v) {
			return v, n, true
		}
	}

	return 0, 0, false
}

// forecast is the forecast as it was out by t: days from t's in the zone, each model's
// high and low of a day made of its hours, empty where an hour has none; the hours too when
// asked. Its notes say what to know of it; false when no model had any forecast.
func (r *modelRuns) forecast(q ports.ForecastQuery, days int, t time.Time) (ports.Forecast, []string, bool) {
	f := ports.Forecast{Latitude: r.lat, Longitude: r.lon, Zone: r.zone}
	today := dateIn(t, r.loc)
	last := today.AddDate(0, 0, days-1)

	// Each day's hours.
	byDate := map[string][]int{}

	for i, h := range r.hours {
		if d := dateIn(h, r.loc); !d.Before(today) && !d.After(last) {
			byDate[d.Format(time.DateOnly)] = append(byDate[d.Format(time.DateOnly)], i)
		}
	}

	var (
		some, older, reach bool
		gaps               []string
	)

	for d := today; !d.After(last); d = d.AddDate(0, 0, 1) {
		date := d.Format(time.DateOnly)
		daily := ports.DailyForecast{Date: date, High: map[string]*float64{}, Low: map[string]*float64{}}
		hours := byDate[date]

		for _, m := range q.Models {
			high, low, whole := math.Inf(-1), math.Inf(1), len(hours) > 0

			for _, i := range hours {
				v, n, ok := r.at(m, i, t)

				switch {
				case !ok && daysBefore(r.hours[i], t) > ports.MaxDaysBefore:
					reach, whole = true, false
				case !ok:
					whole = false

					if !slices.Contains(gaps, m) {
						gaps = append(gaps, m)
					}
				default:
					some = true
					older = older || n > daysBefore(r.hours[i], t)
					high, low = max(high, v), min(low, v)
				}
			}

			if len(hours) == 0 {
				reach = true
			}

			if whole {
				daily.High[m], daily.Low[m] = &high, &low
			} else {
				daily.High[m], daily.Low[m] = nil, nil
			}
		}

		f.Daily = append(f.Daily, daily)

		if q.Hourly {
			for _, i := range hours {
				hour := ports.HourlyForecast{Time: r.hours[i].In(r.loc).Format("2006-01-02T15:04"), Temp: map[string]*float64{}}

				for _, m := range q.Models {
					hour.Temp[m] = nil
					if v, _, ok := r.at(m, i, t); ok {
						hour.Temp[m] = &v
					}
				}

				f.Hourly = append(f.Hourly, hour)
			}
		}
	}

	if !some {
		return f, nil, false
	}

	notes := []string{noteRuns}

	if older {
		notes = append(notes, noteOlder)
	}

	if reach {
		notes = append(notes, noteReach)
	}

	for _, m := range gaps {
		notes = append(notes, fmt.Sprintf(noteGap, m))
	}

	return f, notes, true
}

// dateIn is t's day in loc, at its midnight in UTC: a calendar day to count with.
func dateIn(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()

	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func minDate(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}

	return a
}

// Reports.

// outAt is when a report is taken as out: reportOut after it was observed, or when the
// service received it, if later.
func outAt(o ports.Observation) time.Time {
	at := o.ObservedAt.Add(reportOut)
	if o.ReceivedAt.After(at) {
		return o.ReceivedAt
	}

	return at
}

// What a station's reports in a backtest say of themselves.
const (
	noteArchive = "Reports from before the last 30 days came from the Iowa Environmental Mesonet's archive, which does " +
		"not keep whether a report was routine: those off the station's regular minutes that day were taken as special."
	noteStationGap = "Station %s had more than 2 hours between routine reports in the 30 hours before a reading: its " +
		"high and low come from the reports there were."
)

// reportsAt are a station's reports of the hours before t that were out by t, the latest
// first, as aviationweather.gov gives the reports of the last hours. It says what the
// backtest should know of them.
func (w *Weather) reportsAt(ctx context.Context, station string, hours int, t time.Time) ([]ports.Observation, []string, error) {
	station = strings.ToUpper(strings.TrimSpace(station))
	since := t.Add(-time.Duration(min(max(hours, 1), 72)) * time.Hour)

	var (
		out     []ports.Observation
		archive bool
	)

	// A report observed at t was not out by t: the days before it.
	for d := since.UTC().Truncate(day); d.Before(t); d = d.Add(day) {
		k, err := w.day(ctx, station, d, t)
		if err != nil {
			return nil, nil, err
		}

		archive = archive || (k.archive && len(k.reports) > 0)

		for _, o := range k.reports {
			if !o.ObservedAt.Before(since) && !outAt(o).After(t) {
				out = append(out, o)
			}
		}
	}

	slices.SortStableFunc(out, func(a, b ports.Observation) int { return b.ObservedAt.Compare(a.ObservedAt) })

	var notes []string

	if archive {
		notes = append(notes, noteArchive)
	}

	if len(out) > 0 && gapped(out, since, t) {
		notes = append(notes, fmt.Sprintf(noteStationGap, station))
	}

	return out, notes, nil
}

// gapped says routine reports, the latest first, are further apart than reportGap from
// since to t, its ends counted.
func gapped(obs []ports.Observation, since, t time.Time) bool {
	last := t

	for _, o := range obs {
		if !o.Routine {
			continue
		}

		if last.Sub(o.ObservedAt) > reportGap {
			return true
		}

		last = o.ObservedAt
	}

	return last.Sub(since) > reportGap
}

// day is a station's reports of the UTC day from start, kept where an answer read late
// enough holds what was out by t. Days the Iowa archive answers for are read a block at a
// time, as it takes one request a second.
func (w *Weather) day(ctx context.Context, station string, start, t time.Time) (keptDay, error) {
	key := dayKey{station: station, day: start.Unix() / int64(day/time.Second)}

	if k, ok := w.days.Get(key); ok && fresh(k.at, t) {
		return k, nil
	}

	from, n := key.day, int64(1)
	if block := key.day - key.day%archiveBlock; w.now().Sub(dayStart(block+archiveBlock)) >= archiveAge {
		from, n = block, archiveBlock
	}

	flight := fmt.Sprintf("days|%s|%d|%d", station, from, n)

	v, err, _ := w.group.Do(flight, func() (any, error) {
		got, err := w.archive.PastReports(ctx, station, dayStart(from), dayStart(from+n))
		if err != nil {
			return nil, err
		}

		at := w.now()
		byDay := make(map[int64][]ports.Observation, n)

		for _, o := range got.Reports {
			d := o.ObservedAt.Unix() / int64(day/time.Second)
			byDay[d] = append(byDay[d], o)
		}

		for d := from; d < from+n; d++ {
			w.days.Put(dayKey{station: station, day: d}, keptDay{reports: byDay[d], archive: got.Archive, at: at})
		}

		return keptDay{reports: byDay[key.day], archive: got.Archive, at: at}, nil
	})
	if err != nil {
		return keptDay{}, err
	}

	return v.(keptDay), nil
}

// dayStart is the start of a day counted since 1970, UTC.
func dayStart(d int64) time.Time {
	return time.Unix(d*int64(day/time.Second), 0).UTC()
}

// pastWeather reads the weather as of one backtest's clock, flagging what it should know.
type pastWeather struct{ s *sim }

var _ ports.WeatherReader = pastWeather{}

func (p pastWeather) Forecast(ctx context.Context, q ports.ForecastQuery) (ports.Forecast, error) {
	f, notes, err := p.s.d.deps.Weather.forecastAt(ctx, q, p.s.clock.Now())

	for _, n := range notes {
		p.s.flag(ctx, domain.FlagWeather, n)
	}

	return f, err
}

func (p pastWeather) Observations(ctx context.Context, station string, hours int) ([]ports.Observation, error) {
	obs, notes, err := p.s.d.deps.Weather.reportsAt(ctx, station, hours, p.s.clock.Now())

	for _, n := range notes {
		p.s.flag(ctx, domain.FlagWeather, n)
	}

	return obs, err
}
