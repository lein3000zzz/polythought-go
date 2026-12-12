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
// key with no member. A claim's is pending until its order fills, held by run meanwhile.
type remembered struct {
	member    string
	at, until time.Time

	claim   domain.ClaimID
	pending bool
	run     domain.ExecutionID
}

// counts says whether an entry counts at now, remembered after since: a pending one always.
func (e remembered) counts(since, now time.Time) bool {
	return e.pending || (e.at.After(since) && e.until.After(now))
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
		if e.counts(since, now) {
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

// held is how many entries a key holds unexpired at now, or pending; its lock held.
func (m *memory) held(s slot, now time.Time) int {
	n := 0

	for _, e := range m.keys[s] {
		if e.pending || e.until.After(now) {
			n++
		}
	}

	return n
}

func (m *memory) AdmitClaims(_ context.Context, run domain.ExecutionID, claims []domain.Claim, limit int, since, now time.Time) ([]domain.ClaimID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(claims) == 0 {
		return nil, nil
	}

	s := slot{claims[0].WorkflowID, claims[0].NodeID, claims[0].Key}
	held := 0

	for _, e := range m.keys[s] {
		if e.counts(since, now) {
			held++
		}
	}

	var admitted []domain.ClaimID

	for _, c := range claims[:max(0, min(limit-held, len(claims)))] {
		m.keys[s] = append(m.keys[s], remembered{member: string(c.ID), at: c.At, until: c.Until, claim: c.ID, pending: true, run: run})
		admitted = append(admitted, c.ID)
	}

	return admitted, nil
}

func (m *memory) RememberClaims(_ context.Context, run domain.ExecutionID, claims []domain.Claim) ([]domain.ClaimID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var (
		fresh []domain.ClaimID
		keys  []string
	)

	for _, c := range claims {
		s := slot{c.WorkflowID, c.NodeID, c.Key}
		if slices.Contains(keys, c.Key) || m.held(s, c.At) > 0 {
			continue
		}

		m.keys[s] = []remembered{{at: c.At, until: c.Until, claim: c.ID, pending: true, run: run}}
		keys, fresh = append(keys, c.Key), append(fresh, c.ID)
	}

	return fresh, nil
}

func (m *memory) Commit(_ context.Context, ids []domain.ClaimID, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, entries := range m.keys {
		for i, e := range entries {
			if e.pending && slices.Contains(ids, e.claim) {
				entries[i].at, entries[i].until = at, at.Add(e.until.Sub(e.at))
				entries[i].pending, entries[i].run = false, ""
			}
		}
	}

	return nil
}

func (m *memory) Release(_ context.Context, ids []domain.ClaimID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for s, entries := range m.keys {
		left := slices.DeleteFunc(entries, func(e remembered) bool { return e.pending && e.run == "" && slices.Contains(ids, e.claim) })
		if len(left) == 0 {
			delete(m.keys, s)
		} else {
			m.keys[s] = left
		}
	}

	return nil
}

func (m *memory) EndRun(_ context.Context, run domain.ExecutionID) ([]domain.ClaimID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out []domain.ClaimID

	for _, entries := range m.keys {
		for i, e := range entries {
			if e.run == run && run != "" {
				entries[i].run = ""
				out = append(out, e.claim)
			}
		}
	}

	return out, nil
}

// Orphans: a test run never waits, so no run holds what it made once it ended.
func (m *memory) Orphans(context.Context) ([]domain.ClaimID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out []domain.ClaimID

	for _, entries := range m.keys {
		for i, e := range entries {
			if e.pending {
				entries[i].run = ""
				out = append(out, e.claim)
			}
		}
	}

	return out, nil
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
		left := slices.DeleteFunc(entries, func(e remembered) bool { return !e.pending && !e.until.After(now) })
		n += len(entries) - len(left)

		if len(left) == 0 {
			delete(m.keys, s)
		} else {
			m.keys[s] = left
		}
	}

	return n, nil
}
