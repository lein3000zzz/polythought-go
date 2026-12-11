package testruns

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

var _ ports.PluginStore = (*store)(nil)

// store is what a test run's plugin nodes store, in memory: it starts empty, and goes
// with the run.
type store struct {
	mu     sync.Mutex
	values map[ports.PluginNode]map[string]json.RawMessage
}

func newStore() *store {
	return &store{values: map[ports.PluginNode]map[string]json.RawMessage{}}
}

func (s *store) Get(_ context.Context, n ports.PluginNode, key string) (json.RawMessage, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	v, ok := s.values[n][key]

	return v, ok, nil
}

func (s *store) Set(_ context.Context, n ports.PluginNode, key string, value json.RawMessage, most int, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	size := len(key) + len(value)

	for k, v := range s.values[n] {
		if k != key {
			size += len(k) + len(v)
		}
	}

	if most > 0 && size > most {
		return domain.ErrStoreFull
	}

	if s.values[n] == nil {
		s.values[n] = map[string]json.RawMessage{}
	}

	s.values[n][key] = slices.Clone(value)

	return nil
}

func (s *store) Delete(_ context.Context, n ports.PluginNode, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.values[n], key)

	return nil
}

func (s *store) Keys(_ context.Context, n ports.PluginNode, prefix, after string, limit int) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []string

	for k := range s.values[n] {
		if strings.HasPrefix(k, prefix) && k > after {
			out = append(out, k)
		}
	}

	slices.Sort(out)

	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}

	return out, nil
}
