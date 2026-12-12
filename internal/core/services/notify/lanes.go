package notify

import (
	"context"
	"sync"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// lanes sends to phones on workers of their own, running no more than perUserSends of one
// user's sends at once; the rest of theirs wait their turn, up to parkedPerUser. So a user
// whose phones take long to answer holds up their own alerts, and nobody else's.
type lanes struct {
	workers int
	ready   chan phoneJob
	dropped func(j phoneJob)

	mu     sync.Mutex
	busy   map[domain.UserID]int        // sends ready or running
	parked map[domain.UserID][]phoneJob // and waiting their turn
}

func newLanes(workers int, dropped func(j phoneJob)) *lanes {
	return &lanes{
		workers: workers, ready: make(chan phoneJob, phoneQueueSize), dropped: dropped,
		busy: make(map[domain.UserID]int), parked: make(map[domain.UserID][]phoneJob),
	}
}

// submit takes j to send, without blocking, and says whether it did: not when its user
// has too many waiting already, nor when the lanes are full.
func (l *lanes) submit(j phoneJob) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.busy[j.user] >= perUserSends {
		if len(l.parked[j.user]) >= parkedPerUser {
			return false
		}

		l.parked[j.user] = append(l.parked[j.user], j)

		return true
	}

	select {
	case l.ready <- j:
		l.busy[j.user]++
		return true
	default:
		return false
	}
}

// done ends a send of user's, and starts the next of theirs that waits.
func (l *lanes) done(user domain.UserID) {
	l.mu.Lock()
	defer l.mu.Unlock()

	for len(l.parked[user]) > 0 {
		next := l.parked[user][0]
		l.parked[user] = l.parked[user][1:]

		if len(l.parked[user]) == 0 {
			delete(l.parked, user)
		}

		select {
		case l.ready <- next:
			return // the send's place passes to it
		default:
			l.dropped(next)
		}
	}

	if l.busy[user]--; l.busy[user] <= 0 {
		delete(l.busy, user)
	}
}

// run sends with send until ctx is done.
func (l *lanes) run(ctx context.Context, send func(context.Context, phoneJob)) {
	for range l.workers {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case j := <-l.ready:
					send(ctx, j)
					l.done(j.user)
				}
			}
		}()
	}
}
