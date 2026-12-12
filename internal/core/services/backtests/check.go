package backtests

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/ai"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/telegram"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
)

// plan is how a backtest runs a workflow: its triggers as it fires them, the nodes it
// skips, and what it flags of them from the start.
type plan struct {
	triggers []*trigger
	skip     []domain.NodeID
	flags    []domain.BacktestFlag
}

// What a backtest says of the triggers it cannot fire.
const neverTrigger = "%s triggers cannot be backtested: what starts them cannot be replayed from the past"

// planFor is how a backtest from from runs w, with the node types of its owner: refused,
// saying why, when its triggers cannot be fired in the past, or a node that cannot look
// back is set to refuse.
func planFor(reg *engine.Registry, w domain.Workflow, from time.Time, minInterval time.Duration) (plan, error) {
	var (
		p       plan
		manual  []domain.NodeID
		refused []string
	)

	for _, n := range w.Nodes {
		typ, isTrigger, ok := reg.Type(n.Type)
		if !ok {
			return plan{}, fmt.Errorf("%w: node %q is of type %q, which does not exist", domain.ErrInvalidInput, n.ID, n.Type)
		}

		params, err := engine.LiteralParams(typ, n.Params).Resolve(engine.ItemRef{})
		if err != nil {
			return plan{}, err
		}

		if isTrigger {
			tr, err := triggerFor(n, typ, params, from, minInterval)
			if err != nil {
				return plan{}, err
			}

			switch {
			case tr == nil:
				manual = append(manual, n.ID)
			case tr.wallet != nil && len(tr.wallet.wallets) == 0:
				p.triggers = append(p.triggers, tr)
				p.flags = append(p.flags, domain.BacktestFlag{Kind: domain.FlagNote, NodeID: n.ID, Count: 1,
					Text: "Every trader's row is off: it never fires."})
			default:
				p.triggers = append(p.triggers, tr)
			}

			continue
		}

		if typ.LooksBack() {
			continue
		}

		setting, _ := params[engine.InBacktests].(string)

		switch setting {
		case engine.BacktestLive:
			if n.Type == ai.LocalAgentType {
				refused = append(refused, fmt.Sprintf("%s %q cannot run live: its task waits for your agents, and a "+
					"backtest never waits; set it to skip", typ.Label, name(n)))

				continue
			}

			p.flags = append(p.flags, domain.BacktestFlag{Kind: domain.FlagLive, NodeID: n.ID, Count: 1,
				Text: fmt.Sprintf("%s %q ran live, as set to: it saw today, not the past.", typ.Label, name(n))})
		case engine.BacktestSkip:
			p.skip = append(p.skip, n.ID)
			p.flags = append(p.flags, domain.BacktestFlag{Kind: domain.FlagSkipped, NodeID: n.ID, Count: 1,
				Text: fmt.Sprintf("%s %q was skipped, as set to: its items went on unchanged.", typ.Label, name(n))})
		case engine.BacktestRefuse:
			refused = append(refused, fmt.Sprintf("%s %q cannot see the past as it was: set its In backtests to live "+
				"or skip", typ.Label, name(n)))
		default:
			refused = append(refused, fmt.Sprintf("%s %q: set its In backtests to refuse, live or skip, not %v",
				typ.Label, name(n), params[engine.InBacktests]))
		}
	}

	switch {
	case len(refused) > 0:
		return plan{}, fmt.Errorf("%w: %s", domain.ErrNotBacktestable, strings.Join(refused, "; "))
	case len(p.triggers) == 0 && len(manual) > 0:
		return plan{}, fmt.Errorf("%w: "+neverTrigger, domain.ErrNotBacktestable, "Manual")
	case len(p.triggers) == 0:
		return plan{}, fmt.Errorf("%w: it has no trigger", domain.ErrNotBacktestable)
	}

	for _, id := range manual {
		p.flags = append(p.flags, domain.BacktestFlag{Kind: domain.FlagNote, NodeID: id, Count: 1,
			Text: "A Manual trigger never fires in a backtest."})
	}

	if !slices.ContainsFunc(p.triggers, func(t *trigger) bool { return !t.orders }) {
		p.flags = append(p.flags, domain.BacktestFlag{Kind: domain.FlagNote, Count: 1,
			Text: "Order activity alone fires only on orders placed by the workflow's other runs: with no other " +
				"trigger, nothing places any."})
	}

	return p, nil
}

// triggerFor is how a backtest fires a trigger: nil for a Manual one, which never fires;
// an error for one it cannot fire.
func triggerFor(n domain.NodeSpec, typ engine.NodeType, params engine.Params, from time.Time, minInterval time.Duration) (*trigger, error) {
	switch n.Type {
	case triggers.ScheduleType:
		next, err := triggers.ScheduleTimes(params, minInterval, from)
		if err != nil {
			return nil, fmt.Errorf("%w: %q: %w", domain.ErrInvalidInput, name(n), err)
		}

		return &trigger{node: n.ID, name: name(n), params: params, next: next, due: next(from.Add(-time.Nanosecond))}, nil
	case triggers.OrderActivityType:
		return &trigger{node: n.ID, name: name(n), params: params, orders: true}, nil
	case triggers.MarketType:
		tokens, on, batch, err := triggers.MarketSettings(params, minInterval)
		if err != nil {
			return nil, fmt.Errorf("%w: %q: %w", domain.ErrInvalidInput, name(n), err)
		}

		return &trigger{node: n.ID, name: name(n), params: params, market: &marketSpec{tokens: tokens, on: on, batch: batch}}, nil
	case triggers.WalletActivityType:
		wallets, err := triggers.Followed(params)
		if err != nil {
			return nil, fmt.Errorf("%w: %q: %w", domain.ErrInvalidInput, name(n), err)
		}

		return &trigger{node: n.ID, name: name(n), params: params, wallet: &walletSpec{wallets: wallets}}, nil
	case triggers.ManualType:
		return nil, nil
	case triggers.WebhookType, telegram.TriggerType:
		return nil, fmt.Errorf("%w: "+neverTrigger, domain.ErrNotBacktestable, typ.Label)
	}

	return nil, fmt.Errorf("%w: "+neverTrigger, domain.ErrNotBacktestable, typ.Label)
}

// name is a node's name, or its ID.
func name(n domain.NodeSpec) string {
	if n.Name != "" {
		return n.Name
	}

	return string(n.ID)
}
