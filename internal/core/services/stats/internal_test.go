package stats

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// The sampling keeps to the clock, so that one falls on midnight.
func TestUntilNext(t *testing.T) {
	at := func(clock string) time.Time {
		v, err := time.Parse(time.RFC3339, "2026-10-27T"+clock+"Z")
		assert.NoError(t, err)

		return v
	}

	assert.Equal(t, 6*time.Minute, untilNext(at("23:54:00"), 10*time.Minute))
	assert.Equal(t, 10*time.Minute, untilNext(at("23:50:00"), 10*time.Minute), "on the mark, the next one")
	assert.Equal(t, 59*time.Second, untilNext(at("12:00:01"), time.Minute))
	assert.Equal(t, 12*time.Hour, untilNext(at("12:00:00"), 24*time.Hour), "once a day: at midnight, UTC")
}
