package weather_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/adapters/weather"
	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/cities"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

// The fixtures in testdata are the services' own answers, trimmed:
//   - previous_runs_nyc.json: Open-Meteo's Previous Runs for LaGuardia, GFS and ECMWF,
//     20 and 21 November 2026, in °F;
//   - metar_*.json: aviationweather.gov's reports of a UTC day, the fields read kept;
//   - asos_*.csv: the Iowa Environmental Mesonet archive's of the same day.
//
// Denver's day of 8 December 2026 is the one the weather guide tells of: a high of 3.3 °C
// in tenths, 38 °F. LaGuardia's of 7 December has special reports among the hourly ones,
// and London City's half-hourly routine ones.

func fixture(t *testing.T, name string) []byte {
	t.Helper()

	b, err := os.ReadFile("testdata/" + name)
	require.NoError(t, err)

	return b
}

func TestPreviousRuns(t *testing.T) {
	ctx := context.Background()
	q := ports.PreviousRunsQuery{
		Latitude: 40.77945, Longitude: -73.88027, Models: []string{"gfs_seamless", "ecmwf_ifs025"},
		From: "2026-11-20", To: "2026-11-21", Zone: "America/New_York", Fahrenheit: true,
	}

	t.Run("each model's hours, by how many days before them each run made them", func(t *testing.T) {
		om := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(fixture(t, "previous_runs_nyc.json")) })

		got, err := client(t, weather.Config{PreviousRunsURL: om.srv.URL}, nil).PreviousRuns(ctx, q)
		require.NoError(t, err)

		asked := om.last.Load().URL.Query()
		assert.Equal(t, "temperature_2m,temperature_2m_previous_day1,temperature_2m_previous_day2,temperature_2m_previous_day3,"+
			"temperature_2m_previous_day4,temperature_2m_previous_day5,temperature_2m_previous_day6,temperature_2m_previous_day7",
			asked.Get("hourly"))
		assert.Equal(t, "gfs_seamless,ecmwf_ifs025", asked.Get("models"))
		assert.Equal(t, "2026-11-20", asked.Get("start_date"))
		assert.Equal(t, "2026-11-21", asked.Get("end_date"))
		assert.Equal(t, "unixtime", asked.Get("timeformat"))
		assert.Equal(t, "America/New_York", asked.Get("timezone"))
		assert.Equal(t, "fahrenheit", asked.Get("temperature_unit"))
		assert.Equal(t, "Polythought-Weather/1", om.last.Load().Header.Get("User-Agent"))

		assert.Equal(t, "America/New_York", got.Zone)
		require.Len(t, got.Hours, 48, "two days of hours")

		nyc, err := time.LoadLocation("America/New_York")
		require.NoError(t, err)
		assert.Equal(t, time.Date(2026, 11, 20, 0, 0, 0, 0, nyc).UTC(), got.Hours[0], "from the first day's midnight there")

		require.Len(t, got.Temps["gfs_seamless"], ports.MaxDaysBefore+1)
		assert.Equal(t, f(46.4), got.Temps["gfs_seamless"][0][0], "as the latest run had it")
		assert.Equal(t, f(45.2), got.Temps["gfs_seamless"][1][0], "as forecast a day before")
		assert.Equal(t, f(42.3), got.Temps["ecmwf_ifs025"][7][0], "and 7 days before")
	})

	t.Run("with a key, the customer API", func(t *testing.T) {
		free := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
		paid := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) })

		c := client(t, weather.Config{PreviousRunsURL: free.srv.URL, CustomerPreviousRunsURL: paid.srv.URL, Key: func() string { return "k-secret" }}, nil)

		_, err := c.PreviousRuns(ctx, q)
		require.ErrorIs(t, err, domain.ErrUnavailable)
		assert.NotContains(t, err.Error(), "k-secret")
		assert.Zero(t, free.asked.Load())
		assert.Equal(t, "k-secret", paid.last.Load().URL.Query().Get("apikey"))
	})
}

// sources serve one station's day from both services, as their fixtures have it.
func sources(t *testing.T, metar, asos string) (*server, *server) {
	t.Helper()

	awc := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(fixture(t, metar)) })
	iem := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(fixture(t, asos)) })

	return awc, iem
}

func TestPastReports(t *testing.T) {
	ctx := context.Background()
	since := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	until := since.Add(24 * time.Hour)

	t.Run("from aviationweather.gov within 30 days", func(t *testing.T) {
		awc, iem := sources(t, "metar_kden_20261208.json", "asos_kden_20261208.csv")
		now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

		got, err := client(t, weather.Config{MetarURL: awc.srv.URL, ASOS: iem.srv.URL}, func() time.Time { return now }).
			PastReports(ctx, "kden", since, until)
		require.NoError(t, err)
		assert.False(t, got.Archive)
		assert.Zero(t, iem.asked.Load())

		asked := awc.last.Load().URL.Query()
		assert.Equal(t, "KDEN", asked.Get("ids"))
		assert.Equal(t, "24", asked.Get("hours"))
		assert.Equal(t, "2026-12-09T00:00:00Z", asked.Get("date"), "the hours before the span's end")

		require.Len(t, got.Reports, 24)
		assert.Equal(t, time.Date(2026, 12, 8, 0, 53, 0, 0, time.UTC), got.Reports[0].ObservedAt, "the oldest first")
		assert.Equal(t, time.Date(2026, 12, 8, 0, 56, 26, 491_000_000, time.UTC), got.Reports[0].ReceivedAt)
	})

	t.Run("from the Iowa archive before", func(t *testing.T) {
		awc, iem := sources(t, "metar_kden_20261208.json", "asos_kden_20261208.csv")
		now := time.Date(2027, 1, 20, 0, 0, 0, 0, time.UTC)

		got, err := client(t, weather.Config{MetarURL: awc.srv.URL, ASOS: iem.srv.URL}, func() time.Time { return now }).
			PastReports(ctx, "KDEN", since, until)
		require.NoError(t, err)
		assert.True(t, got.Archive)
		assert.Zero(t, awc.asked.Load())

		asked := iem.last.Load().URL.Query()
		assert.Equal(t, "KDEN", asked.Get("station"))
		assert.Equal(t, "metar", asked.Get("data"))
		assert.Equal(t, "2026-12-08T00:00Z", asked.Get("sts"))
		assert.Equal(t, "2026-12-09T00:00Z", asked.Get("ets"))
		assert.Equal(t, "3,4", asked.Get("report_type"), "routine and special, not the five-minute ones")

		require.Len(t, got.Reports, 24)
		assert.Equal(t, "KDEN", got.Reports[0].Station, "the station as asked for, which the archive gives as DEN")
		assert.True(t, got.Reports[0].ReceivedAt.IsZero(), "the archive does not say")
	})

	t.Run("all aviationweather.gov gives is too many to trust", func(t *testing.T) {
		many := make([]string, 400)
		for i := range many {
			many[i] = fmt.Sprintf(`{"icaoId":"KDEN","obsTime":%d,"metarType":"SPECI","rawOb":"SPECI KDEN"}`, since.Unix()+int64(i*60))
		}

		awc := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("[" + strings.Join(many, ",") + "]"))
		})
		now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)

		_, err := client(t, weather.Config{MetarURL: awc.srv.URL}, func() time.Time { return now }).PastReports(ctx, "KDEN", since, until)
		require.ErrorIs(t, err, domain.ErrUnavailable)
	})

	t.Run("not a station", func(t *testing.T) {
		_, err := client(t, weather.Config{}, nil).PastReports(ctx, "Denver", since, until)
		require.ErrorIs(t, err, weather.ErrStation)
	})
}

// TestTheSourcesAgree reads the same days from both: the same reports, the same tenths of
// a degree, the same routine ones, the same wind.
func TestTheSourcesAgree(t *testing.T) {
	ctx := context.Background()

	for _, c := range []struct {
		station, day      string
		routine, specials int
	}{
		{"KDEN", "20261208", 24, 0},
		{"KLGA", "20261207", 24, 6},
		{"EGLC", "20261207", 48, 0},
	} {
		t.Run(c.station, func(t *testing.T) {
			awc, iem := sources(t, "metar_"+strings.ToLower(c.station)+"_"+c.day+".json", "asos_"+strings.ToLower(c.station)+"_"+c.day+".csv")
			cfg := weather.Config{MetarURL: awc.srv.URL, ASOS: iem.srv.URL}

			since, err := time.Parse("20060102", c.day)
			require.NoError(t, err)

			until := since.Add(24 * time.Hour)

			recent, err := client(t, cfg, func() time.Time { return until.Add(48 * time.Hour) }).PastReports(ctx, c.station, since, until)
			require.NoError(t, err)

			old, err := client(t, cfg, func() time.Time { return until.Add(60 * 24 * time.Hour) }).PastReports(ctx, c.station, since, until)
			require.NoError(t, err)

			require.False(t, recent.Archive)
			require.True(t, old.Archive)
			require.Len(t, old.Reports, len(recent.Reports))

			routine := 0

			for i, a := range recent.Reports {
				b := old.Reports[i]
				at := a.ObservedAt.Format("15:04")

				assert.Equal(t, a.ObservedAt, b.ObservedAt)
				assert.Equal(t, a.TempC, b.TempC, "%s's temperature", at)
				assert.Equal(t, a.DewpointC, b.DewpointC, "%s's dew point", at)
				assert.Equal(t, a.Routine, b.Routine, "%s routine or special", at)
				assert.Equal(t, a.WindDir, b.WindDir, "%s's wind", at)
				assert.Equal(t, a.WindKt, b.WindKt, "%s's wind", at)
				assert.Equal(t, a.GustKt, b.GustKt, "%s's gusts", at)

				if a.Routine {
					routine++
				}
			}

			assert.Equal(t, c.routine, routine)
			assert.Equal(t, c.specials, len(recent.Reports)-routine)
		})
	}

	t.Run("Denver's whole-degree high from either", func(t *testing.T) {
		awc, iem := sources(t, "metar_kden_20261208.json", "asos_kden_20261208.csv")
		cfg := weather.Config{MetarURL: awc.srv.URL, ASOS: iem.srv.URL}
		since := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
		denver, ok := cities.Find("Denver")
		require.True(t, ok)

		for _, now := range []time.Time{since.Add(3 * 24 * time.Hour), since.Add(60 * 24 * time.Hour)} {
			got, err := client(t, cfg, func() time.Time { return now }).PastReports(ctx, "KDEN", since, since.Add(24*time.Hour))
			require.NoError(t, err)

			high := -100.0
			for _, o := range got.Reports {
				if o.Routine && *o.TempC > high {
					high = *o.TempC
				}
			}

			assert.InDelta(t, 3.3, high, 0, "the T-group's tenths, from the archive too")
			assert.Equal(t, 38, denver.Rounding.Whole(high, true), "37.94 °F, so 38: the body's 3 °C would be 37")
		}
	})
}

func TestReportsReadFromTheirText(t *testing.T) {
	iem := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("station,valid,metar\n" +
			"UUWW,2026-11-01 00:00,UUWW 010000Z 22004MPS 9999 OVC020 M00/M02 Q1012\n" +
			"UUWW,2026-11-01 00:30,UUWW 010030Z VRB01MPS 9999 OVC020 M01/ Q1012\n" +
			"KLGA,2026-11-01 01:00,KLGA 010100Z 31023G39KT 10SM 09/M04 A2992 RMK AO2 T10001011\n" +
			"KLGA,2026-11-01 01:30,null\n"))
	})

	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	since := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	got, err := client(t, weather.Config{ASOS: iem.srv.URL}, func() time.Time { return now }).PastReports(context.Background(), "UUWW", since, since.Add(time.Hour+time.Minute))
	require.NoError(t, err)
	require.Len(t, got.Reports, 3, "the row with no report left out")

	assert.Equal(t, f(0), got.Reports[0].TempC, "M00 is 0")
	assert.Equal(t, f(-2), got.Reports[0].DewpointC)
	assert.Equal(t, 8, *got.Reports[0].WindKt, "4 m/s in knots, rounded as aviationweather.gov rounds it")
	assert.Nil(t, got.Reports[1].WindDir, "variable")
	assert.Nil(t, got.Reports[1].DewpointC, "none given")
	assert.Equal(t, f(0), got.Reports[2].TempC, "the T-group over the body: T1000 is 0.0")
	assert.Equal(t, f(-1.1), got.Reports[2].DewpointC)
	assert.Equal(t, 39, *got.Reports[2].GustKt)
}
