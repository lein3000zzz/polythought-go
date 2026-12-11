package code

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// What all the owner's workflows hold, in the mode the run's workflow trades in, and the
// owner's cap on one market: so code can see what its other workflows bought, and size
// its buys within the cap.

var errNoExposures = errors.New("what your workflows hold cannot be read on this server")

// mode is how the run's workflow trades now: whose holdings, and which cap, the code sees.
func (s *Service) mode(ctx context.Context, workflow domain.WorkflowID) (domain.TradingMode, error) {
	if s.data.Exposures == nil {
		return "", errNoExposures
	}

	return s.data.Exposures.Mode(ctx, workflow)
}

func (s *Service) holdings(ctx context.Context, owner domain.UserID, workflow domain.WorkflowID, raw json.RawMessage) (any, error) {
	var args struct {
		Market string `json:"market"`
	}

	if err := decode(raw, &args); err != nil {
		return nil, err
	}

	if args.Market != "" && !strings.HasPrefix(args.Market, "0x") {
		return nil, errors.New("market is a condition ID, 0x…")
	}

	mode, err := s.mode(ctx, workflow)
	if err != nil {
		return nil, err
	}

	held, err := s.data.Exposures.HoldingsAcross(ctx, owner, mode, domain.MarketID(args.Market))
	if err != nil {
		return nil, err
	}

	out := make([]map[string]any, len(held))

	for i, h := range held {
		workflows := make([]map[string]any, len(h.Workflows))
		for j, w := range h.Workflows {
			workflows[j] = map[string]any{
				"id": string(w.WorkflowID), "name": w.Name, "deleted": w.Deleted,
				"shares": w.Shares.String(), "cost": money(w.Cost),
				"restingShares": w.RestingShares.String(), "resting": money(w.Resting),
			}
		}

		out[i] = map[string]any{
			"mode": string(mode), "marketId": string(h.Market), "tokenId": string(h.Token),
			"shares": h.Shares.String(), "cost": money(h.Cost),
			"restingShares": h.RestingShares.String(), "resting": money(h.Resting),
			"workflows": workflows,
		}
	}

	return out, nil
}

func (s *Service) marketCap(ctx context.Context, owner domain.UserID, workflow domain.WorkflowID, raw json.RawMessage) (any, error) {
	var args struct {
		Market string `json:"market"`
	}

	if err := decode(raw, &args); err != nil {
		return nil, err
	}

	if !strings.HasPrefix(args.Market, "0x") {
		return nil, errors.New("give a market's condition ID, 0x…")
	}

	mode, err := s.mode(ctx, workflow)
	if err != nil {
		return nil, err
	}

	r, err := s.data.Exposures.MarketRoom(ctx, owner, mode, domain.MarketID(args.Market))
	if err != nil {
		return nil, err
	}

	out := map[string]any{
		"mode": string(r.Mode), "marketId": string(r.Market), "cap": nil, "left": nil,
		"held": money(r.Held), "resting": money(r.Resting), "used": money(r.Used),
	}

	if r.HasCap {
		out["cap"], out["left"] = money(r.Cap), money(r.Left)
	}

	return out, nil
}

// money is dollars as text, to the cent: the cap is in cents, and the rest are compared
// with it. Costs keep their places, as fees go to five.
func money(d decimal.Decimal) string {
	if d.Equal(d.Truncate(2)) {
		return d.StringFixed(2)
	}

	return d.String()
}
