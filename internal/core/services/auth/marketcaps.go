package auth

import (
	"context"
	"fmt"

	"github.com/shopspring/decimal"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// SetMarketCaps sets the most the user puts in any one market across all their
// workflows, paper and live, in place of what they set before: nil for no cap. Only at a
// browser: the caps hold back what the user's agents and tokens trade, so none of them
// may raise or remove one.
func (s *Service) SetMarketCaps(ctx context.Context, p Principal, c domain.MarketCaps) error {
	if !p.ViaSession() {
		return fmt.Errorf("%w: only you, at a browser, change your cap on one market", domain.ErrForbidden)
	}

	if err := c.Check(); err != nil {
		return err
	}

	if err := s.repos.Users.SetMarketCaps(ctx, p.User.ID, c); err != nil {
		return err
	}

	s.log.Info(ctx, "Market caps set", "user_id", p.User.ID, "paper", capText(c.Paper), "live", capText(c.Live))

	return nil
}

func capText(c *decimal.Decimal) string {
	if c == nil {
		return "none"
	}

	return c.StringFixed(2)
}
