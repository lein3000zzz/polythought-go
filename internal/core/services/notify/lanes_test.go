package notify

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

func TestLanes(t *testing.T) {
	var dropped []int

	l := newLanes(1, func(j phoneJob) { dropped = append(dropped, j.attempt) })
	job := func(user domain.UserID, n int) phoneJob { return phoneJob{user: user, attempt: n} }

	// Two of bob's at once, the rest of his waiting their turn, to a limit.
	for n := range perUserSends + parkedPerUser {
		require.True(t, l.submit(job("bob", n)), n)
	}

	assert.False(t, l.submit(job("bob", 99)), "too many of his waiting")
	assert.True(t, l.submit(job("alice", 0)), "another user's goes ahead of them")
	assert.Len(t, l.ready, perUserSends+1)

	// Each of bob's that ends lets the next of his in, in order.
	for n := range perUserSends {
		assert.Equal(t, n, (<-l.ready).attempt)
	}

	assert.Equal(t, domain.UserID("alice"), (<-l.ready).user)

	l.done("bob")
	assert.Equal(t, perUserSends, (<-l.ready).attempt)

	l.done("alice")
	assert.NotContains(t, l.busy, domain.UserID("alice"))

	// All of his ended, none is left behind.
	for range parkedPerUser {
		l.done("bob")
	}

	l.done("bob")
	assert.Empty(t, l.busy)
	assert.Empty(t, l.parked)
	assert.Empty(t, dropped)
}
