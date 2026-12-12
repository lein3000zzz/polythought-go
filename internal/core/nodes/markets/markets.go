package markets

import (
	"context"
	"fmt"
	"time"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/shape"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
)

const MarketsType = "polymarket.markets"

// DefaultMaxMarkets is the most markets a Markets or Search markets node fetches in a
// run, unless an admin says.
const DefaultMaxMarkets = 1000

var _ engine.Node = (*Markets)(nil)

// Markets lists markets once per input item and emits one item per market.
type Markets struct {
	reader ports.MarketReader
	max    func() int // the markets a run may fetch, as an admin set; nil for the default
	now    func() time.Time
}

func NewMarkets(reader ports.MarketReader, max func() int) *Markets {
	return &Markets{reader: reader, max: max, now: time.Now}
}

// WithClock replaces time.Now, for tests.
func (n *Markets) WithClock(now func() time.Time) *Markets {
	n.now = now
	return n
}

func (*Markets) Type() engine.NodeType {
	return engine.NodeType{
		Name:        MarketsType,
		Reads:       true, // retried 3 times to begin with (D440)
		Label:       "Markets",
		Description: "Looks up markets, one item per market.",
		Inputs:      []string{engine.DefaultPort},
		Outputs:     []string{engine.DefaultPort},
		Items:       shape.Own(MarketFields()...),
		Params: []engine.ParamSpec{
			{Name: "limit", Label: "Limit", Description: limitDescription, Kind: engine.ParamNumber, Default: 20},
			{Name: "closed", Label: "Include closed", Kind: engine.ParamBool, Default: false},
			{Name: "slugs", Label: "Slugs", Description: "Only these markets.", Kind: engine.ParamList},
			{Name: "tagIds", Label: "Tag IDs", Description: "Only markets with these tags.", Kind: engine.ParamList},
			{
				Name: "endsAfter", Label: "Ends after", Kind: engine.ParamNumber,
				Description: "In days from the run, like 7: only markets scheduled to end after then. " +
					"The scheduled end is when Polymarket expects to settle it; a market can close earlier. " +
					"Negative counts back. Empty for no bound.",
			},
			{
				Name: "endsBefore", Label: "Ends before", Kind: engine.ParamNumber,
				Description: "In days from the run, like 45: only markets scheduled to end before then. " +
					"Empty for no bound.",
			},
			{
				Name: "minLiquidity", Label: "Least liquidity", Kind: engine.ParamDecimal,
				Description: "Only markets with at least this many dollars on their order books. Empty for any.",
			},
			{
				Name: "minVolume", Label: "Least volume", Kind: engine.ParamDecimal,
				Description: "Only markets that have traded at least this many dollars over their life, " +
					"not only the last 24 hours. Empty for any.",
			},
		},
	}
}

// Run fails an input item, not the node, when its lookup fails.
func (n *Markets) Run(ctx context.Context, rc engine.RunContext, in engine.Ports) (engine.Ports, error) {
	out := engine.Ports{}
	now := ports.Now(ctx, n.now)

	for i, item := range in[engine.DefaultPort] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		src := engine.ItemRef{Port: engine.DefaultPort, Index: i}

		filter, err := n.filter(rc, src, now)
		if err != nil {
			return nil, err // bad config fails the node for every item alike
		}

		page, err := n.reader.ListMarkets(ctx, filter)
		if err != nil {
			out.Fail(item, src, err)
			continue
		}

		for _, m := range page.Items {
			out.Add(engine.DefaultPort, engine.Item{JSON: MarketItem(m), Source: []engine.ItemRef{src}})
		}
	}

	return out, nil
}

func (n *Markets) filter(rc engine.RunContext, src engine.ItemRef, now time.Time) (ports.MarketFilter, error) {
	p, err := rc.Params.Resolve(src)
	if err != nil {
		return ports.MarketFilter{}, err
	}

	limit, err := p.Int("limit")
	if err != nil {
		return ports.MarketFilter{}, err
	}

	if err := checkLimit(limit, n.max); err != nil {
		return ports.MarketFilter{}, err
	}

	closed, err := p.Bool("closed")
	if err != nil {
		return ports.MarketFilter{}, err
	}

	slugs, err := optionalStrings(p, "slugs")
	if err != nil {
		return ports.MarketFilter{}, err
	}

	tags, err := optionalStrings(p, "tagIds")
	if err != nil {
		return ports.MarketFilter{}, err
	}

	f := ports.MarketFilter{Limit: limit, Closed: &closed, Slugs: slugs, TagIDs: tags}

	if f.EndsAfter, err = daysFrom(p, "endsAfter", now); err != nil {
		return ports.MarketFilter{}, err
	}

	if f.EndsBefore, err = daysFrom(p, "endsBefore", now); err != nil {
		return ports.MarketFilter{}, err
	}

	if !f.EndsAfter.IsZero() && !f.EndsBefore.IsZero() && !f.EndsAfter.Before(f.EndsBefore) {
		return ports.MarketFilter{}, fmt.Errorf("%w: ends after %v must be fewer days than ends before %v",
			engine.ErrInvalidParam, p["endsAfter"], p["endsBefore"])
	}

	if f.MinLiquidity, err = atLeast(p, "minLiquidity"); err != nil {
		return ports.MarketFilter{}, err
	}

	if f.MinVolume, err = atLeast(p, "minVolume"); err != nil {
		return ports.MarketFilter{}, err
	}

	return f, nil
}

// daysFrom is the time a setting's whole days from now, in UTC, or zero when it is empty.
func daysFrom(p engine.Params, name string, now time.Time) (time.Time, error) {
	if p[name] == nil {
		return time.Time{}, nil
	}

	days, err := p.Int(name)
	if err != nil {
		return time.Time{}, err
	}

	return now.UTC().AddDate(0, 0, days), nil
}

// atLeast is a setting's dollar minimum, or zero when it is empty.
func atLeast(p engine.Params, name string) (decimal.Decimal, error) {
	if p[name] == nil {
		return decimal.Zero, nil
	}

	d, err := p.Decimal(name)
	if err != nil {
		return decimal.Zero, err
	}

	if d.IsNegative() {
		return decimal.Zero, fmt.Errorf("%w %q: %s is below 0", engine.ErrInvalidParam, name, d)
	}

	return d, nil
}

// limitDescription is what the Markets and Search markets nodes say of their limit.
const limitDescription = "Most markets to return, fetched from Polymarket a hundred at a time, up to the " +
	"instance's most: 1,000 unless an admin says otherwise."

// checkLimit refuses a limit above the most markets a node fetches in a run: max's, as an
// admin set, or DefaultMaxMarkets where it is nil or gives 0.
func checkLimit(limit int, max func() int) error {
	most := DefaultMaxMarkets
	if max != nil {
		if m := max(); m > 0 {
			most = m
		}
	}

	if limit > most {
		return fmt.Errorf("%w: limit %d: at most %d markets a node fetches a run, as an admin sets", engine.ErrInvalidParam, limit, most)
	}

	return nil
}
