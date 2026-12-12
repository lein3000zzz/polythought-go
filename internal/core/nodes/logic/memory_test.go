package logic_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

var _ ports.NodeMemory = (*memory)(nil)

// memory is node memory in maps: workflow/node/key to what Remember keeps, and to the
// entries Admit let in.
type memory struct {
	mu      sync.Mutex
	keys    map[string]entry
	entries map[string][]entry
	members map[string]map[string]entry // what Gather keeps: by key, then member
	err     error
}

// entry is remembered from at until until, or while it is pending, a claim's.
type entry struct {
	at, until time.Time
	claim     domain.ClaimID
	pending   bool
	run       domain.ExecutionID
}

func (e entry) held(now time.Time) bool { return e.pending || e.until.After(now) }

func newMemory() *memory {
	return &memory{keys: map[string]entry{}, entries: map[string][]entry{}, members: map[string]map[string]entry{}}
}

func memKey(wf domain.WorkflowID, node domain.NodeID, k string) string {
	return string(wf) + "/" + string(node) + "/" + k
}

func (m *memory) Remember(_ context.Context, wf domain.WorkflowID, node domain.NodeID, keys []string, now, expires time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.err != nil {
		return nil, m.err
	}

	var fresh []string

	for _, k := range keys {
		if e, held := m.keys[memKey(wf, node, k)]; held && e.held(now) {
			continue
		}

		m.keys[memKey(wf, node, k)] = entry{at: now, until: expires}
		fresh = append(fresh, k)
	}

	return fresh, nil
}

func (m *memory) Admit(_ context.Context, wf domain.WorkflowID, node domain.NodeID, key string, members []string, limit int, since, now, expires time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.err != nil {
		return nil, m.err
	}

	held := m.heldSince(memKey(wf, node, key), since, now)

	admitted := members[:max(0, min(limit-held, len(members)))]
	for range admitted {
		m.entries[memKey(wf, node, key)] = append(m.entries[memKey(wf, node, key)], entry{at: now, until: expires})
	}

	return admitted, nil
}

func (m *memory) Gather(_ context.Context, wf domain.WorkflowID, node domain.NodeID, key, member string, since, now, expires time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.err != nil {
		return 0, m.err
	}

	k := memKey(wf, node, key)
	if m.members[k] == nil {
		m.members[k] = map[string]entry{}
	}

	m.members[k][member] = entry{at: now, until: expires}

	n := 0

	for _, e := range m.members[k] {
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

	for k, e := range m.keys {
		if strings.HasPrefix(k, memKey(wf, node, "")) && e.held(now) {
			n++
		}
	}

	for k, es := range m.entries {
		for _, e := range es {
			if strings.HasPrefix(k, memKey(wf, node, "")) && e.held(now) {
				n++
			}
		}
	}

	return n, nil
}

func (m *memory) Forget(_ context.Context, wf domain.WorkflowID, node domain.NodeID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k := range m.keys {
		if strings.HasPrefix(k, memKey(wf, node, "")) {
			delete(m.keys, k)
		}
	}

	return nil
}

func (m *memory) ForgetOthers(context.Context, domain.WorkflowID, []domain.NodeID) error { return nil }

func (m *memory) Sweep(context.Context, time.Time) (int, error) { return 0, nil }

// heldSince is how many entries of a key count: remembered after since and alive at now,
// or pending. Its lock held.
func (m *memory) heldSince(k string, since, now time.Time) int {
	n := 0

	for _, e := range m.entries[k] {
		if e.pending || (e.at.After(since) && e.until.After(now)) {
			n++
		}
	}

	return n
}

func (m *memory) AdmitClaims(_ context.Context, run domain.ExecutionID, claims []domain.Claim, limit int, since, now time.Time) ([]domain.ClaimID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.err != nil {
		return nil, m.err
	}

	if len(claims) == 0 {
		return nil, nil
	}

	k := memKey(claims[0].WorkflowID, claims[0].NodeID, claims[0].Key)

	var admitted []domain.ClaimID

	for _, c := range claims[:max(0, min(limit-m.heldSince(k, since, now), len(claims)))] {
		m.entries[k] = append(m.entries[k], entry{at: c.At, until: c.Until, claim: c.ID, pending: true, run: run})
		admitted = append(admitted, c.ID)
	}

	return admitted, nil
}

func (m *memory) RememberClaims(_ context.Context, run domain.ExecutionID, claims []domain.Claim) ([]domain.ClaimID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.err != nil {
		return nil, m.err
	}

	var fresh []domain.ClaimID

	for _, c := range claims {
		k := memKey(c.WorkflowID, c.NodeID, c.Key)
		if e, held := m.keys[k]; held && e.held(c.At) {
			continue
		}

		m.keys[k] = entry{at: c.At, until: c.Until, claim: c.ID, pending: true, run: run}
		fresh = append(fresh, c.ID)
	}

	return fresh, nil
}

// each calls f with every entry kept, to change it; its lock held.
func (m *memory) each(f func(e *entry)) {
	for k, e := range m.keys {
		f(&e)
		m.keys[k] = e
	}

	for _, es := range m.entries {
		for i := range es {
			f(&es[i])
		}
	}
}

func (m *memory) Commit(_ context.Context, ids []domain.ClaimID, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.each(func(e *entry) {
		if e.pending && slices.Contains(ids, e.claim) {
			e.at, e.until, e.pending, e.run = at, at.Add(e.until.Sub(e.at)), false, ""
		}
	})

	return nil
}

func (m *memory) Release(_ context.Context, ids []domain.ClaimID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	gone := func(e entry) bool { return e.pending && e.run == "" && slices.Contains(ids, e.claim) }

	for k, e := range m.keys {
		if gone(e) {
			delete(m.keys, k)
		}
	}

	for k, es := range m.entries {
		m.entries[k] = slices.DeleteFunc(es, gone)
	}

	return nil
}

func (m *memory) EndRun(_ context.Context, run domain.ExecutionID) ([]domain.ClaimID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out []domain.ClaimID

	m.each(func(e *entry) {
		if e.run == run && run != "" {
			e.run = ""
			out = append(out, e.claim)
		}
	})

	return out, nil
}

func (m *memory) Orphans(context.Context) ([]domain.ClaimID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out []domain.ClaimID

	m.each(func(e *entry) {
		if e.pending {
			e.run = ""
			out = append(out, e.claim)
		}
	})

	return out, nil
}
