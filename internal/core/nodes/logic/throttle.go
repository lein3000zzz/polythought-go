package logic

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/fields"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/shape"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

const (
	ThrottleType = "logic.throttle"

	// PortLimited takes the items over the limit (D143).
	PortLimited = "limited"
)

var _ engine.Node = (*Throttle)(nil)

// Throttle lets at most so many items through in the last period (D123, D143), counted
// per value of a field or all together, in node memory: across runs and restarts, two
// runs at once counting each other's.
type Throttle struct {
	memory ports.NodeMemory
	now    func() time.Time
}

func NewThrottle(memory ports.NodeMemory) *Throttle {
	return &Throttle{memory: memory, now: time.Now}
}

// WithClock replaces time.Now, for tests.
func (t *Throttle) WithClock(now func() time.Time) *Throttle {
	t.now = now
	return t
}

func (*Throttle) Type() engine.NodeType {
	return engine.NodeType{
		Name:  ThrottleType,
		Label: "Throttle",
		Description: "Lets at most so many items through in a period, like 3 copies of a trader a day, counted per " +
			"value of a field or all together; the rest leave from limited. It remembers across runs and restarts. " +
			"With Count set to filled, an item counts only once an order placed for it fills, so a copy that never " +
			"happened leaves its place free.",
		Inputs:    []string{engine.DefaultPort},
		Outputs:   []string{engine.DefaultPort, PortLimited},
		Items:     shape.Passed(),
		Remembers: true,
		Params: []engine.ParamSpec{
			{
				Name: "limit", Label: "At most", Kind: engine.ParamNumber, Required: true,
				Description: "How many items may go on in a period.",
			},
			{
				Name: "per", Label: "In", Kind: engine.ParamDuration, Default: "24h",
				Description: "The period they count over, back from each item: 24h is any 24 hours.",
			},
			{
				Name: "field", Label: "Count per", Kind: engine.ParamString, Field: true,
				Description: "Counts each value of this field on its own, e.g. trader.address for each trader. " +
					"Empty: all items together.",
			},
			countParam("takes a place"),
		},
	}
}

// throttled is an item counted: a member of its key.
type throttled struct {
	item   engine.Item
	src    engine.ItemRef
	member string
}

func (t *Throttle) Run(ctx context.Context, rc engine.RunContext, in engine.Ports) (engine.Ports, error) {
	// The settings cannot depend on an item: the items are counted together.
	p, err := rc.Params.Resolve(engine.ItemRef{Port: engine.DefaultPort})
	if err != nil {
		return nil, err
	}

	limit, err := p.Int("limit")
	if err != nil {
		return nil, err
	}

	if limit < 1 {
		return nil, fmt.Errorf("%w %q: let at least one item through", engine.ErrInvalidParam, "limit")
	}

	per, err := p.Duration("per")
	if err != nil {
		return nil, err
	}

	field, _ := p.String("field") // empty: all together

	fill, err := filled(p)
	if err != nil {
		return nil, err
	}

	var (
		out   = engine.Ports{}
		all   []throttled
		keys  []string // in the order first seen
		byKey = map[string][]throttled{}
	)

	for i, item := range in[engine.DefaultPort] {
		src := engine.ItemRef{Port: engine.DefaultPort, Index: i}
		key := ""

		if field != "" {
			v, ok := fields.Lookup(item.JSON, field)
			if !ok || v == nil {
				out.Fail(item, src, fmt.Errorf("field %q is missing, so the item cannot be counted", field))
				continue
			}

			key = fields.Format(v)
		}

		if _, seen := byKey[key]; !seen {
			keys = append(keys, key)
		}

		e := throttled{item: item, src: src, member: uuid.NewString()}
		all = append(all, e)
		byKey[key] = append(byKey[key], e)
	}

	now := ports.Now(ctx, t.now)
	through := map[string]bool{}
	claims := map[string]domain.Claim{} // filling: each item's, by its member

	for _, key := range keys {
		entries := byKey[key]

		if fill {
			admitted, err := t.claim(ctx, rc, key, entries, limit, per, now, claims)
			if err != nil {
				return nil, err
			}

			for _, m := range admitted {
				through[m] = true
			}

			continue
		}

		members := make([]string, len(entries))
		for i, e := range entries {
			members[i] = e.member
		}

		admitted, err := t.memory.Admit(ctx, rc.WorkflowID, rc.NodeID, key, members, limit, now.Add(-per), now, now.Add(per))
		if err != nil {
			return nil, fmt.Errorf("count the items: %w", err)
		}

		for _, m := range admitted {
			through[m] = true
		}
	}

	pending := 0

	for _, e := range all { // in the order they came
		it := engine.Item{JSON: e.item.JSON, Source: []engine.ItemRef{e.src}}
		port := PortLimited

		if through[e.member] {
			port = engine.DefaultPort

			if c, ok := claims[e.member]; ok {
				it.Claims = []domain.Claim{c}
				pending++
			}
		}

		out.Add(port, it)
	}

	logPending(rc, pending)

	return out, nil
}

// claim lets in, counting them filling, as many of a key's items as there is room for
// besides those counted and those pending: their members.
func (t *Throttle) claim(ctx context.Context, rc engine.RunContext, key string, entries []throttled, limit int,
	per time.Duration, now time.Time, claims map[string]domain.Claim,
) ([]string, error) {
	asked := make([]domain.Claim, len(entries))
	for i, e := range entries {
		asked[i] = domain.Claim{
			ID: domain.ClaimID(e.member), WorkflowID: rc.WorkflowID, NodeID: rc.NodeID, Key: key, At: now, Until: now.Add(per),
			State: domain.ClaimPending,
		}
	}

	admitted, err := t.memory.AdmitClaims(ctx, rc.ExecutionID, asked, limit, now.Add(-per), now)
	if err != nil {
		return nil, fmt.Errorf("count the items: %w", err)
	}

	members := make([]string, 0, len(admitted))

	for _, id := range admitted {
		for _, c := range asked {
			if c.ID == id {
				claims[string(id)] = c
			}
		}

		members = append(members, string(id))
	}

	return members, nil
}
