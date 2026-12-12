package ports

import (
	"context"
	"time"
)

// WeatherReader reads forecasts and airports' observations (D441), for the weather nodes.
type WeatherReader interface {
	// Forecast is the daily highs and lows, and the hourly temperatures when asked, of
	// each model for a place.
	Forecast(ctx context.Context, q ForecastQuery) (Forecast, error)
	// Observations are a station's reports of the last hours, the latest first; none for
	// a station that reported nothing.
	Observations(ctx context.Context, station string, hours int) ([]Observation, error)
}

type ForecastQuery struct {
	Latitude, Longitude float64
	// Models are Open-Meteo's names of them, like gfs_seamless.
	Models []string
	Days   int
	Hourly bool
	// Zone is the time zone the days are in; empty for the place's own.
	Zone       string
	Fahrenheit bool
}

// Forecast is each model's temperatures, by model name, nil where a model has none.
type Forecast struct {
	// Latitude and Longitude are those of the forecast's grid point.
	Latitude, Longitude float64
	Zone                string
	Daily               []DailyForecast
	Hourly              []HourlyForecast
}

type DailyForecast struct {
	Date      string // 2026-11-24
	High, Low map[string]*float64
}

type HourlyForecast struct {
	Time string // 2026-11-24T06:00, local
	Temp map[string]*float64
}

// Observation is one report of a station, a METAR or a SPECI.
type Observation struct {
	Station, Name string
	ObservedAt    time.Time
	// ReceivedAt is when the service received it; zero where it does not say.
	ReceivedAt time.Time
	// Routine says it is a METAR, not a special report (SPECI).
	Routine bool
	// TempC and DewpointC are in °C, to the tenth where the report gives tenths.
	TempC, DewpointC *float64
	WindDir          *int // degrees; nil for variable or calm
	WindKt, GustKt   *int
	Raw              string
}

// WeatherArchive reads the weather as it was, for backtests: forecasts as the models'
// runs issued them, and airports' past reports.
type WeatherArchive interface {
	// PreviousRuns are each model's hourly temperatures at a place over some days, as its
	// runs forecast them a whole number of days before each hour.
	PreviousRuns(ctx context.Context, q PreviousRunsQuery) (PreviousRuns, error)
	// PastReports are a station's reports observed from since, included, to until, not.
	PastReports(ctx context.Context, station string, since, until time.Time) (PastReports, error)
}

// MaxDaysBefore is how many days before an hour Open-Meteo keeps the forecasts of it.
const MaxDaysBefore = 7

type PreviousRunsQuery struct {
	Latitude, Longitude float64
	// Models are Open-Meteo's names of them, like gfs_seamless.
	Models []string
	// From and To are the first and the last day, both included, in Zone: 2026-11-24.
	From, To string
	// Zone is the time zone the days are in; empty for the place's own.
	Zone       string
	Fahrenheit bool
}

// PreviousRuns are each model's forecasts of a place's hours, by how many days before each
// hour they were made.
type PreviousRuns struct {
	// Latitude and Longitude are those of the forecast's grid point.
	Latitude, Longitude float64
	Zone                string
	Hours               []time.Time
	// Temps are each model's temperatures of Hours, by model name, forecast n days before
	// each hour: Temps[model][n][i], n from 0, the latest run, to MaxDaysBefore. Nil where
	// the model has none.
	Temps map[string][][]*float64
}

// PastReports are a station's reports over a past span.
type PastReports struct {
	// Reports are the oldest first.
	Reports []Observation
	// Archive says they came from the Iowa Environmental Mesonet's archive, which does not
	// keep whether a report was routine or special: those off the station's regular times
	// are taken as special.
	Archive bool
}
