package auth_test

import (
	"context"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/services/auth"
)

func dollarsOf(s string) *decimal.Decimal {
	v := decimal.RequireFromString(s)
	return &v
}

// A user sets their cap on one market at a browser; their agents and tokens read it but
// cannot change it, to raise it, remove it, or lower it.
func TestSetMarketCaps(t *testing.T) {
	ctx := context.Background()
	u := user("u1", domain.RoleUser)

	t.Run("kept, paper and live apart; none for no cap", func(t *testing.T) {
		d := newDeps(t)
		caps := domain.MarketCaps{Paper: dollarsOf("40"), Live: nil}
		d.users.EXPECT().SetMarketCaps(mock.Anything, u.ID, caps).Return(nil)

		require.NoError(t, newService(t, d, config(domain.RegistrationOpen)).SetMarketCaps(ctx, sessionPrincipal(u), caps))
	})

	for name, p := range map[string]auth.Principal{
		"an API token": tokenPrincipal(u),
		"an agent":     {User: u, GrantID: "g-1", Agent: "Claude Code", Scopes: []domain.Scope{domain.ScopeSettings, domain.ScopeLive}},
		"Telegram":     {User: u},
	} {
		t.Run(name+" cannot change it", func(t *testing.T) {
			for _, caps := range []domain.MarketCaps{{}, {Paper: dollarsOf("1000")}, {Live: dollarsOf("1")}} {
				err := newService(t, newDeps(t), config(domain.RegistrationOpen)).SetMarketCaps(ctx, p, caps)
				require.ErrorIs(t, err, domain.ErrForbidden)
			}
		})
	}

	for name, caps := range map[string]domain.MarketCaps{
		"zero":           {Paper: dollarsOf("0")},
		"negative":       {Live: dollarsOf("-5")},
		"part of a cent": {Live: dollarsOf("40.001")},
		"too much":       {Paper: dollarsOf("10000000.01")},
	} {
		t.Run(name+", refused", func(t *testing.T) {
			err := newService(t, newDeps(t), config(domain.RegistrationOpen)).SetMarketCaps(ctx, sessionPrincipal(u), caps)
			require.ErrorIs(t, err, domain.ErrInvalidInput)
		})
	}
}
