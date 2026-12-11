package markets

import (
	"context"
	"fmt"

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
}

func NewMarkets(reader ports.MarketReader, max func() int) *Markets {
	return &Markets{reader: reader, max: max}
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
		},
	}
}

// Run fails an input item, not the node, when its lookup fails.
func (n *Markets) Run(ctx context.Context, rc engine.RunContext, in engine.Ports) (engine.Ports, error) {
	out := engine.Ports{}

	for i, item := range in[engine.DefaultPort] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		src := engine.ItemRef{Port: engine.DefaultPort, Index: i}

		filter, err := n.filter(rc, src)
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

func (n *Markets) filter(rc engine.RunContext, src engine.ItemRef) (ports.MarketFilter, error) {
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

	return ports.MarketFilter{Limit: limit, Closed: &closed, Slugs: slugs, TagIDs: tags}, nil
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
