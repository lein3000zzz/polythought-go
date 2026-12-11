package workflows

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// maxValue is the most of one setting's value a change's description shows.
const maxValue = 160

// Changes is what a new graph changes of a workflow's, by ID: the nodes added, removed and
// changed, where they sit on the canvas aside, and the connections added and removed.
type Changes struct {
	NodesAdded         []domain.NodeID
	NodesRemoved       []domain.NodeID
	NodesChanged       []domain.NodeID
	ConnectionsAdded   []domain.Connection
	ConnectionsRemoved []domain.Connection
}

// diff is what after changes of before's graph, by ID.
func (s *Service) diff(before, after domain.Workflow) Changes {
	var c Changes

	had := nodesByID(before.Nodes)
	kept := map[domain.NodeID]bool{}

	for _, n := range after.Nodes {
		old, ok := had[n.ID]
		if !ok {
			c.NodesAdded = append(c.NodesAdded, n.ID)
			continue
		}

		kept[n.ID] = true

		if len(s.nodeChanges(old, n)) > 0 {
			c.NodesChanged = append(c.NodesChanged, n.ID)
		}
	}

	for _, n := range before.Nodes {
		if !kept[n.ID] {
			c.NodesRemoved = append(c.NodesRemoved, n.ID)
		}
	}

	c.ConnectionsAdded, c.ConnectionsRemoved = connectionChanges(before.Connections, after.Connections)

	return c
}

// changes says what a new graph changes of a workflow, a line each, for its user to read
// before they confirm it (A3): its name, the nodes added, removed and changed, setting by
// setting, and the connections. Personal settings say only that they changed.
func (s *Service) changes(before, after domain.Workflow) string {
	var lines []string

	if before.Name != after.Name {
		lines = append(lines, fmt.Sprintf("Name: %q → %q", before.Name, after.Name))
	}

	had := nodesByID(before.Nodes)
	kept := map[domain.NodeID]bool{}

	for _, n := range after.Nodes {
		old, ok := had[n.ID]
		if !ok {
			lines = append(lines, fmt.Sprintf("+ node %s (%s)%s", n.ID, n.Type, s.settingsOf(n, nil)))
			continue
		}

		kept[n.ID] = true

		if what := s.nodeChanges(old, n); len(what) > 0 {
			lines = append(lines, fmt.Sprintf("~ node %s (%s): %s", n.ID, n.Type, strings.Join(what, "; ")))
		}
	}

	for _, n := range before.Nodes {
		if !kept[n.ID] {
			lines = append(lines, fmt.Sprintf("- node %s (%s)", n.ID, n.Type))
		}
	}

	added, removed := connectionChanges(before.Connections, after.Connections)

	for _, c := range added {
		lines = append(lines, "+ connection "+connectionOf(c))
	}

	for _, c := range removed {
		lines = append(lines, "- connection "+connectionOf(c))
	}

	if len(lines) == 0 {
		return "Nothing but where its nodes sit on the canvas."
	}

	return strings.Join(lines, "\n")
}

func nodesByID(nodes []domain.NodeSpec) map[domain.NodeID]domain.NodeSpec {
	byID := make(map[domain.NodeID]domain.NodeSpec, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}

	return byID
}

// nodeChanges is what changed of a node kept, a part each: none when nothing did but
// where it sits on the canvas.
func (s *Service) nodeChanges(old, n domain.NodeSpec) []string {
	var what []string

	if old.Type != n.Type {
		what = append(what, fmt.Sprintf("type %s → %s", old.Type, n.Type))
	}

	if old.Name != n.Name {
		what = append(what, fmt.Sprintf("name %q → %q", old.Name, n.Name))
	}

	if old.Notes != n.Notes {
		what = append(what, "notes changed")
	}

	if old.ContinueOnFail != n.ContinueOnFail {
		what = append(what, fmt.Sprintf("continue on failure %t → %t", old.ContinueOnFail, n.ContinueOnFail))
	}

	if retryOf(old) != retryOf(n) {
		what = append(what, fmt.Sprintf("retry %s → %s", retryOf(old), retryOf(n)))
	}

	if changed := s.settingsOf(n, &old); changed != "" {
		what = append(what, strings.TrimPrefix(changed, ": "))
	}

	return what
}

// connectionChanges are the connections after has and before had not, and those before
// had and after has not, each in its graph's order.
func connectionChanges(before, after []domain.Connection) (added, removed []domain.Connection) {
	was := map[string]bool{}
	for _, c := range before {
		was[connectionOf(c)] = true
	}

	is := map[string]bool{}

	for _, c := range after {
		is[connectionOf(c)] = true

		if !was[connectionOf(c)] {
			added = append(added, c)
		}
	}

	for _, c := range before {
		if !is[connectionOf(c)] {
			removed = append(removed, c)
		}
	}

	return added, removed
}

func connectionOf(c domain.Connection) string {
	return fmt.Sprintf("%s.%s → %s.%s", c.From, c.FromPort, c.To, c.ToPort)
}

// settingsOf is a node's settings, as ": key value, …" for one added, or those that
// changed since old, as "key old → new; …"; empty when none did.
func (s *Service) settingsOf(n domain.NodeSpec, old *domain.NodeSpec) string {
	personal := map[string]bool{}
	if s.personal != nil {
		for _, k := range s.personal(n.Type) {
			personal[k] = true
		}
	}

	keys := slices.Sorted(maps.Keys(n.Params))
	if old != nil {
		for k := range old.Params {
			if _, ok := n.Params[k]; !ok {
				keys = append(keys, k)
			}
		}

		slices.Sort(keys)
	}

	var parts []string

	for _, k := range keys {
		v, now := n.Params[k]

		if old == nil {
			if personal[k] {
				parts = append(parts, k+" set (personal)")
			} else {
				parts = append(parts, k+" "+shown(v))
			}

			continue
		}

		was, before := old.Params[k]

		switch {
		case before && now && shown(was) == shown(v):
			continue
		case personal[k]:
			parts = append(parts, k+" changed (personal)")
		case !before:
			parts = append(parts, k+" "+shown(v))
		case !now:
			parts = append(parts, k+" removed")
		default:
			parts = append(parts, fmt.Sprintf("%s %s → %s", k, shown(was), shown(v)))
		}
	}

	if len(parts) == 0 {
		return ""
	}

	if old == nil {
		return ": " + strings.Join(parts, ", ")
	}

	return strings.Join(parts, "; ")
}

// shown is a setting's value as JSON, cut to maxValue.
func shown(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}

	text := string(data)
	if len([]rune(text)) > maxValue {
		text = string([]rune(text)[:maxValue]) + "…"
	}

	return text
}

// retryOf is a node's Retry setting as a change shows it.
func retryOf(n domain.NodeSpec) string {
	if n.Retry == nil {
		return "default"
	}

	return strconv.Itoa(*n.Retry)
}
