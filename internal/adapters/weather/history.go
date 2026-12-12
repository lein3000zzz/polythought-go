package weather

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lein3000zzz/the-watchers/pkg/observability/tracing"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/time/rate"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// The weather as it was, for backtests.
//
// Forecasts come from Open-Meteo's Previous Runs API: each hour as the model's runs
// forecast it 0 to 7 days before, a series each (temperature_2m_previous_day1 and so on).
// Most models are kept from January 2024, GFS from March 2021.
//
// Reports come from aviationweather.gov while it keeps them, 30 days, and from the Iowa
// Environmental Mesonet's ASOS archive before. The two give the same reports, with the
// same tenths of °C: aviationweather.gov takes a report's temperature from its T-group,
// and the archive keeps the report as sent, which is read here the same way. The archive
// does not keep whether a report was a METAR or a SPECI, so a report is taken as routine
// when it came at one of the station's regular minutes that day, as every METAR does.

const (
	// metarKept is how far back aviationweather.gov answers for: 30 days, a day spared
	// for the time a backtest takes.
	metarKept = 29 * 24 * time.Hour
	// metarMost is the most reports aviationweather.gov gives in one answer.
	metarMost = 400
	// knotsPerMPS turns metres a second into knots, as aviationweather.gov does.
	knotsPerMPS = 1.943844
	knotsPerKMH = 1 / 1.852
)

// pace keeps to each service's limits on what backtests read: the Iowa archive takes one
// request a second from an address, aviationweather.gov 100 a minute, and Open-Meteo's
// free API 600 a minute.
type pace struct {
	runs, metar, asos *rate.Limiter
}

func newPace() pace {
	return pace{
		runs:  rate.NewLimiter(rate.Every(200*time.Millisecond), 5),
		metar: rate.NewLimiter(rate.Every(time.Second), 5),
		asos:  rate.NewLimiter(rate.Every(1100*time.Millisecond), 1),
	}
}

// PreviousRuns are each model's hourly temperatures at a place over the days asked, as its
// runs forecast them a whole number of days before each hour.
func (c *Client) PreviousRuns(ctx context.Context, q ports.PreviousRunsQuery) (r ports.PreviousRuns, err error) {
	done := c.kit.Start(ctx, opPreviousRuns)
	defer func() { done(err == nil) }()

	return tracing.InScope(ctx, c.scope, opPreviousRuns, func(ctx context.Context, span trace.Span) (ports.PreviousRuns, error) {
		if len(q.Models) == 0 {
			return ports.PreviousRuns{}, fmt.Errorf("%w: no model asked for", domain.ErrInvalidInput)
		}

		variables := make([]string, 0, ports.MaxDaysBefore+1)
		for n := range ports.MaxDaysBefore + 1 {
			variables = append(variables, runVariable(n))
		}

		v := url.Values{}
		v.Set("latitude", strconv.FormatFloat(q.Latitude, 'f', 4, 64))
		v.Set("longitude", strconv.FormatFloat(q.Longitude, 'f', 4, 64))
		v.Set("hourly", strings.Join(variables, ","))
		v.Set("models", strings.Join(q.Models, ","))
		v.Set("start_date", q.From)
		v.Set("end_date", q.To)
		v.Set("timeformat", "unixtime")

		zone := q.Zone
		if zone == "" {
			zone = "auto"
		}

		v.Set("timezone", zone)

		if q.Fahrenheit {
			v.Set("temperature_unit", "fahrenheit")
		}

		span.SetAttributes(attribute.String("weather.models", v.Get("models")), attribute.String("weather.from", q.From),
			attribute.String("weather.to", q.To))

		base, key := c.cfg.PreviousRunsURL, c.key()
		if key != "" {
			base = c.cfg.CustomerPreviousRunsURL
		}

		if err := c.pace.runs.Wait(ctx); err != nil {
			return ports.PreviousRuns{}, err
		}

		body, err := c.fetch(ctx, base+"?"+withKey(v, key).Encode(), "application/json")
		if err != nil {
			return ports.PreviousRuns{}, err
		}

		return previousRuns(body, q.Models)
	})
}

// runVariable is the hourly temperature forecast n days before.
func runVariable(n int) string {
	if n == 0 {
		return "temperature_2m"
	}

	return fmt.Sprintf("temperature_2m_previous_day%d", n)
}

// previousRuns is Open-Meteo's answer as the runs of each model.
func previousRuns(body []byte, models []string) (ports.PreviousRuns, error) {
	var om openMeteo
	if err := json.Unmarshal(body, &om); err != nil {
		return ports.PreviousRuns{}, fmt.Errorf("open-meteo: the answer is not one: %w", err)
	}

	var stamps []int64
	if err := json.Unmarshal(om.Hourly["time"], &stamps); err != nil {
		return ports.PreviousRuns{}, errors.New("open-meteo: the answer has no hours")
	}

	r := ports.PreviousRuns{
		Latitude: om.Latitude, Longitude: om.Longitude, Zone: om.Timezone,
		Hours: make([]time.Time, len(stamps)), Temps: make(map[string][][]*float64, len(models)),
	}

	for i, s := range stamps {
		r.Hours[i] = time.Unix(s, 0).UTC()
	}

	for _, m := range models {
		r.Temps[m] = make([][]*float64, ports.MaxDaysBefore+1)
	}

	for n := range ports.MaxDaysBefore + 1 {
		for m, values := range series(om.Hourly, runVariable(n), models) {
			r.Temps[m][n] = values
		}
	}

	return r, nil
}

// PastReports are a station's reports observed from since to until, until not included,
// the oldest first: from aviationweather.gov while it keeps them, else from the Iowa
// archive.
func (c *Client) PastReports(ctx context.Context, station string, since, until time.Time) (r ports.PastReports, err error) {
	done := c.kit.Start(ctx, opPastReports)
	defer func() { done(err == nil) }()

	return tracing.InScope(ctx, c.scope, opPastReports, func(ctx context.Context, span trace.Span) (ports.PastReports, error) {
		station = strings.ToUpper(strings.TrimSpace(station))
		if !icao.MatchString(station) {
			return ports.PastReports{}, fmt.Errorf("%w: %q: %w", domain.ErrInvalidInput, station, ErrStation)
		}

		if !until.After(since) {
			return ports.PastReports{}, fmt.Errorf("%w: reports from %s to %s", domain.ErrInvalidInput, since, until)
		}

		archive := since.Before(c.now().Add(-metarKept))
		span.SetAttributes(attribute.String("weather.station", station), attribute.Bool("weather.archive", archive))

		var (
			obs []ports.Observation
			err error
		)

		if archive {
			obs, err = c.asosReports(ctx, station, since, until)
		} else {
			obs, err = c.metarReports(ctx, station, since, until)
		}

		if err != nil {
			return ports.PastReports{}, err
		}

		kept := obs[:0]
		for _, o := range obs {
			if !o.ObservedAt.Before(since) && o.ObservedAt.Before(until) {
				kept = append(kept, o)
			}
		}

		slices.SortStableFunc(kept, func(a, b ports.Observation) int { return a.ObservedAt.Compare(b.ObservedAt) })

		return ports.PastReports{Reports: kept, Archive: archive}, nil
	})
}

// metarReports are aviationweather.gov's reports of a span: those of the hours before its
// end.
func (c *Client) metarReports(ctx context.Context, station string, since, until time.Time) ([]ports.Observation, error) {
	v := url.Values{}
	v.Set("ids", station)
	v.Set("format", "json")
	v.Set("hours", strconv.Itoa(int(math.Ceil(until.Sub(since).Hours()))))
	v.Set("date", until.UTC().Format(time.RFC3339))

	if err := c.pace.metar.Wait(ctx); err != nil {
		return nil, err
	}

	body, err := c.fetch(ctx, c.cfg.MetarURL+"?"+v.Encode(), "application/json")
	if err != nil || len(bytes.TrimSpace(body)) == 0 {
		return nil, err // none: it answers 204
	}

	obs, err := awcObservations(body)
	if err != nil {
		return nil, err
	}

	// It gives so many at the most: more would be cut off, unsaid.
	if len(obs) >= metarMost {
		return nil, fmt.Errorf("aviationweather.gov gave %s %d reports from %s, the most it gives: %w", station, len(obs),
			since.UTC().Format(time.RFC3339), domain.ErrUnavailable)
	}

	return obs, nil
}

// asosReports are the Iowa archive's reports of a span: routine and special ones, not the
// five-minute ones some US stations add.
func (c *Client) asosReports(ctx context.Context, station string, since, until time.Time) ([]ports.Observation, error) {
	const minute = "2006-01-02T15:04Z"

	v := url.Values{}
	v.Set("station", station)
	v.Set("data", "metar")
	v.Set("sts", since.UTC().Format(minute))
	v.Set("ets", until.UTC().Format(minute))
	v.Set("tz", "Etc/UTC")
	v.Set("format", "onlycomma")
	v.Set("missing", "null")
	v.Set("report_type", "3,4")

	if err := c.pace.asos.Wait(ctx); err != nil {
		return nil, err
	}

	body, err := c.fetch(ctx, c.cfg.ASOS+"?"+v.Encode(), "text/csv")
	if err != nil {
		return nil, err
	}

	return asosObservations(body, station)
}

// asosObservations are the Iowa archive's rows as observations, each read from its report
// as sent, and told routine or special by the station's regular minutes.
func asosObservations(body []byte, station string) ([]ports.Observation, error) {
	r := csv.NewReader(bytes.NewReader(body))
	r.FieldsPerRecord = -1

	head, err := r.Read()
	if errors.Is(err, io.EOF) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("the Iowa archive: the answer is not one: %w", err)
	}

	valid, raw := column(head, "valid"), column(head, "metar")
	if valid < 0 || raw < 0 {
		return nil, fmt.Errorf("the Iowa archive: the answer has no %q: %s", "valid, metar", strings.Join(head, ","))
	}

	var out []ports.Observation

	for {
		row, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, fmt.Errorf("the Iowa archive: the answer is not one: %w", err)
		}

		if len(row) <= max(valid, raw) || row[raw] == "" || row[raw] == "null" {
			continue
		}

		at, err := time.Parse("2006-01-02 15:04", row[valid])
		if err != nil {
			return nil, fmt.Errorf("the Iowa archive: a report's time %q: %w", row[valid], err)
		}

		o := decode(row[raw])
		o.Station, o.ObservedAt = station, at.UTC()
		out = append(out, o)
	}

	routineByMinutes(out)

	return out, nil
}

func column(head []string, name string) int {
	for i, h := range head {
		if strings.TrimSpace(h) == name {
			return i
		}
	}

	return -1
}

// routineByMinutes marks the reports that came at one of their station's regular minutes
// that day, UTC, as routine: a minute at which it reported in half the hours it reported in
// at least, as METARs come, hourly or half-hourly. A special report comes when the weather
// calls for one, off those minutes; one due at a regular minute is sent as the METAR.
func routineByMinutes(obs []ports.Observation) {
	type key struct {
		day    string
		minute int
	}

	hours := map[string]map[time.Time]bool{}
	at := map[key]map[time.Time]bool{}

	for _, o := range obs {
		day, hour := o.ObservedAt.Format(time.DateOnly), o.ObservedAt.Truncate(time.Hour)
		k := key{day, o.ObservedAt.Minute()}

		if hours[day] == nil {
			hours[day] = map[time.Time]bool{}
		}

		if at[k] == nil {
			at[k] = map[time.Time]bool{}
		}

		hours[day][hour], at[k][hour] = true, true
	}

	for i, o := range obs {
		day := o.ObservedAt.Format(time.DateOnly)
		obs[i].Routine = 2*len(at[key{day, o.ObservedAt.Minute()}]) >= len(hours[day])
	}
}

var (
	// tGroup is a report's temperature and dew point in tenths, in its remarks: T00331111
	// is 3.3 °C and -11.1 °C.
	tGroup = regexp.MustCompile(`^T([01])(\d{3})(?:([01])(\d{3}))?$`)
	// tempGroup is its body's, in whole °C: 03/M11.
	tempGroup = regexp.MustCompile(`^(M?\d{2})/(M?\d{2})?$`)
	// windGroup is its wind: 22009KT, VRB03KT, 31023G39KT, 22004MPS.
	windGroup = regexp.MustCompile(`^(\d{3}|VRB)(\d{2,3})(?:G(\d{2,3}))?(KT|MPS|KMH)$`)
)

// decode reads a report as aviationweather.gov does: its temperature and dew point in
// tenths of °C from its T-group where it has one, else in whole °C from its body; its wind
// in knots.
func decode(raw string) ports.Observation {
	o := ports.Observation{Raw: raw}

	body, remarks, _ := strings.Cut(raw, " RMK ")

	for _, tok := range strings.Fields(body) {
		if m := tempGroup.FindStringSubmatch(tok); m != nil && o.TempC == nil {
			o.TempC, o.DewpointC = whole(m[1]), whole(m[2])
			continue
		}

		if m := windGroup.FindStringSubmatch(tok); m != nil && o.WindKt == nil {
			o.WindDir, o.WindKt, o.GustKt = degrees(m[1]), knots(m[2], m[4]), knots(m[3], m[4])
		}
	}

	for _, tok := range strings.Fields(remarks) {
		if m := tGroup.FindStringSubmatch(tok); m != nil {
			o.TempC = tenths(m[1], m[2])
			if m[4] != "" {
				o.DewpointC = tenths(m[3], m[4])
			}

			break
		}
	}

	return o
}

// whole is a body's temperature, like M04, in °C; nil for none.
func whole(s string) *float64 {
	if s == "" {
		return nil
	}

	n, err := strconv.Atoi(strings.TrimPrefix(s, "M"))
	if err != nil {
		return nil
	}

	v := float64(n)
	if strings.HasPrefix(s, "M") && n != 0 {
		v = -v
	}

	return &v
}

// tenths is a T-group's temperature in °C: sign 1 is below zero.
func tenths(sign, digits string) *float64 {
	n, err := strconv.Atoi(digits)
	if err != nil {
		return nil
	}

	v := float64(n) / 10
	if sign == "1" && n != 0 {
		v = -v
	}

	return &v
}

func degrees(s string) *int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return nil // variable
	}

	return &n
}

// knots is a wind's speed in its unit, in knots, rounded as aviationweather.gov rounds it.
func knots(s, unit string) *int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return nil
	}

	switch unit {
	case "MPS":
		n = int(math.Round(float64(n) * knotsPerMPS))
	case "KMH":
		n = int(math.Round(float64(n) * knotsPerKMH))
	}

	return &n
}
