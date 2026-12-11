package cities_test

import (
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/nodes/cities"
)

func TestCities(t *testing.T) {
	icao := regexp.MustCompile(`^[A-Z0-9]{4}$`)
	names := cities.Names()

	assert.True(t, slices.IsSorted(names), "by name")
	assert.Len(t, slices.Compact(slices.Clone(names)), len(names), "each once")

	for _, c := range cities.All {
		t.Run(c.Name, func(t *testing.T) {
			assert.Regexp(t, icao, c.Station)
			assert.True(t, c.Latitude >= -90 && c.Latitude <= 90 && c.Longitude >= -180 && c.Longitude <= 180)

			_, err := time.LoadLocation(c.Zone)
			require.NoError(t, err, c.Zone)
		})
	}

	nyc, ok := cities.Find(" nyc ")
	require.True(t, ok)
	assert.Equal(t, "KLGA", nyc.Station)
	assert.True(t, nyc.Fahrenheit)

	london, _ := cities.Find("London")
	assert.False(t, london.Fahrenheit, "°C outside the US")

	_, ok = cities.Find("Atlantis")
	assert.False(t, ok)
}

func TestRounding(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    cities.Rounding
		c    float64
		f    bool
		want int
	}{
		// The examples in the METAR markets' rules.
		{name: "13.9 °C counts as 14", r: cities.HalfUp, c: 13.9, want: 14},
		{name: "17.4 °C counts as 17", r: cities.HalfUp, c: 17.4, want: 17},
		{name: "16.5 °C counts as 17, a half up", r: cities.HalfUp, c: 16.5, want: 17},
		{name: "-1.7 °C counts as -2", r: cities.HalfUp, c: -1.7, want: -2},
		{name: "-8.5 °C counts as -8, a half up, not away from zero", r: cities.HalfUp, c: -8.5, want: -8},
		{name: "18.3 °C is 64.94 °F, 65", r: cities.HalfUp, c: 18.3, f: true, want: 65},
		{name: "17.8 °C is 64.04 °F, 64", r: cities.HalfUp, c: 17.8, f: true, want: 64},
		{name: "19 °C is 66.2 °F, 66", r: cities.HalfUp, c: 19, f: true, want: 66},
		{name: "-22.5 °C is -8.5 °F, -8", r: cities.HalfUp, c: -22.5, f: true, want: -8},

		// Halves either side of zero, and either side of a bucket's edge.
		{name: "-0.5 °C counts as 0", r: cities.HalfUp, c: -0.5, want: 0},
		{name: "-0.6 °C counts as -1", r: cities.HalfUp, c: -0.6, want: -1},
		{name: "-0.4 °C counts as 0", r: cities.HalfUp, c: -0.4, want: 0},
		{name: "0.5 °C counts as 1", r: cities.HalfUp, c: 0.5, want: 1},
		{name: "7.5 °C is 45.5 °F, 46", r: cities.HalfUp, c: 7.5, f: true, want: 46},
		{name: "2.5 °C is 36.5 °F, 37", r: cities.HalfUp, c: 2.5, f: true, want: 37},
		{name: "-2.5 °C is 27.5 °F, 28", r: cities.HalfUp, c: -2.5, f: true, want: 28},
		{name: "-12.5 °C is 9.5 °F, 10", r: cities.HalfUp, c: -12.5, f: true, want: 10},
		{name: "-17.5 °C is 0.5 °F, 1", r: cities.HalfUp, c: -17.5, f: true, want: 1},
		{name: "-18.1 °C is -0.58 °F, -1", r: cities.HalfUp, c: -18.1, f: true, want: -1},
		{name: "-40 °C is -40 °F", r: cities.HalfUp, c: -40, f: true, want: -40},

		// Rounded once, from the tenths of °C: 40.46 °F to the tenth is 40.5, which would be 41.
		{name: "4.7 °C is 40.46 °F, 40", r: cities.HalfUp, c: 4.7, f: true, want: 40},
		// A US station's tenths are its whole °F reading: 7.2 °C is 44.96 °F, its 45.
		{name: "7.2 °C is 44.96 °F, 45", r: cities.HalfUp, c: 7.2, f: true, want: 45},
		// Denver's high on 8 December 2026: T00331111 counts as 38, in the 38-39 °F bucket
		// it resolved in; the body's whole 03 would have been 37.4 °F, 37.
		{name: "the T-group's 3.3 °C is 37.94 °F, 38", r: cities.HalfUp, c: 3.3, f: true, want: 38},
		{name: "the body's 3 °C is 37.4 °F, 37", r: cities.HalfUp, c: 3, f: true, want: 37},

		// Hong Kong's: the whole degree at or below.
		{name: "29.9 °C counts as 29 in Hong Kong", r: cities.Down, c: 29.9, want: 29},
		{name: "33.6 °C counts as 33 in Hong Kong", r: cities.Down, c: 33.6, want: 33},
		{name: "26.5 °C counts as 26 in Hong Kong", r: cities.Down, c: 26.5, want: 26},
		{name: "29.0 °C counts as 29 in Hong Kong", r: cities.Down, c: 29.0, want: 29},
		{name: "-0.4 °C counts as -1 at or below", r: cities.Down, c: -0.4, want: -1},
		{name: "21 °C is 69.8 °F, 69 at or below", r: cities.Down, c: 21, f: true, want: 69},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.r.Whole(tc.c, tc.f))
		})
	}

	hk, _ := cities.Find("Hong Kong")
	assert.Equal(t, cities.Down, hk.Rounding)

	nyc, _ := cities.Find("NYC")
	assert.Equal(t, cities.HalfUp, nyc.Rounding, "the METAR cities' rule")
}
