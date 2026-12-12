package relay

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// An installation that fills what is kept of its nonces is refused alone: the others
// still send.
func TestReplaysPerInstallation(t *testing.T) {
	t.Parallel()

	r := newReplays(Config{SendsPerMinute: 1, SendBurst: 2}) // 2 + 10 minutes at 1 a minute
	now := time.Unix(1_700_000_000, 0)

	for i := range 12 {
		assert.Equal(t, replayFirst, r.first("noisy", "n"+strconv.Itoa(i), now), i)
	}

	assert.Equal(t, replaySeen, r.first("noisy", "n0", now))
	assert.Equal(t, replayFull, r.first("noisy", "n12", now), "its own nonces fill what it may keep")
	assert.Equal(t, replayFirst, r.first("quiet", "n0", now), "another installation is not held up by it")

	later := now.Add(10*time.Minute + time.Second)
	assert.Equal(t, replayFirst, r.first("noisy", "n12", later), "room again once its nonces are too old to send again")
	assert.Equal(t, replayFirst, r.first("noisy", "n0", later), "a nonce kept until its time would be stale")
}
