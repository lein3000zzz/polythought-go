package testruns

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

var _ ports.NodeMemory = (*memory)(nil)

// memory is what a test run's nodes remember, in memory: it starts empty, and goes with
// the run. The workflow's own memory is neither read nor changed.
type memory struct {
	mu   sync.Mutex
	keys map[slot][]remembered // by node and key: what Remember, Admit and Gather keep
}

type slot struct {
	wf   domain.WorkflowID
	node domain.NodeID
	key  string
}

// remembered is one entry: a member under a key, from at until until. Remember keeps a
// key with no member.
type remembered struct {
	member    string
	at, until time.Time
}

func newMemory() *memory {
	return &memory{keys: map[slot][]remembered{}}
}

func (m *memory) Remember(_ context.Context, wf domain.WorkflowID, node domain.NodeID, keys []string, now, expires time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var fresh []string

	for _, k := range keys {
		s := slot{wf, node, k}
		if slices.Contains(fresh, k) || m.held(s, now) > 0 {
			continue
		}

		m.keys[s] = []remembered{{at: now, until: expires}}
		fresh = append(fresh, k)
	}

	return fresh, nil
}

func (m *memory) Admit(_ context.Context, wf domain.WorkflowID, node domain.NodeID, key string, members []string, limit int, since, now, expires time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	s := slot{wf, node, key}
	held := 0

	for _, e := range m.keys[s] {
		if e.at.After(since) && e.until.After(now) {
			held++
		}
	}

	admitted := members[:max(0, min(limit-held, len(members)))]
	for _, member := range admitted {
		m.keys[s] = append(m.keys[s], remembered{member: member, at: now, until: expires})
	}

	return admitted, nil
}

func (m *memory) Gather(_ context.Context, wf domain.WorkflowID, node domain.NodeID, key, member string, since, now, expires time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	s := slot{wf, node, key}
	m.keys[s] = slices.DeleteFunc(m.keys[s], func(e remembered) bool { return e.member == member })
	m.keys[s] = append(m.keys[s], remembered{member: member, at: now, until: expires})

	n := 0

	for _, e := range m.keys[s] {
		if e.at.After(since) && e.until.After(now) {
			n++
		}
	}

	return n, nil
}

func (m *memory) Count(_ context.Context, wf domain.WorkflowID, node domain.NodeID, now time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	n := 0

	for s := range m.keys {
		if s.wf == wf && s.node == node {
			n += m.held(s, now)
		}
	}

	return n, nil
}

// held is how many entries a key holds unexpired at now; its lock held.
func (m *memory) held(s slot, now time.Time) int {
	n := 0

	for _, e := range m.keys[s] {
		if e.until.After(now) {
			n++
		}
	}

	return n
}

func (m *memory) Forget(_ context.Context, wf domain.WorkflowID, node domain.NodeID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for s := range m.keys {
		if s.wf == wf && s.node == node {
			delete(m.keys, s)
		}
	}

	return nil
}

func (m *memory) ForgetOthers(_ context.Context, wf domain.WorkflowID, keep []domain.NodeID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for s := range m.keys {
		if s.wf == wf && !slices.Contains(keep, s.node) {
			delete(m.keys, s)
		}
	}

	return nil
}

func (m *memory) Sweep(_ context.Context, now time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	n := 0

	for s, entries := range m.keys {
		left := slices.DeleteFunc(entries, func(e remembered) bool { return !e.until.After(now) })
		n += len(entries) - len(left)

		if len(left) == 0 {
			delete(m.keys, s)
		} else {
			m.keys[s] = left
		}
	}

	return n, nil
}
