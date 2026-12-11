package code_test

import (
	"context"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/ports"
	"github.com/lein3000zzz/polythought-go/internal/core/services/code"
)

// exposures has wf-live trade live and every other workflow on paper, keeping what it was
// asked.
type exposures struct {
	asked []string
}

func (e *exposures) Mode(_ context.Context, w domain.WorkflowID) (domain.TradingMode, error) {
	if w == "wf-live" {
		return domain.ModeLive, nil
	}

	return domain.ModePaper, nil
}

func (e *exposures) HoldingsAcross(_ context.Context, owner domain.UserID, mode domain.TradingMode, market domain.MarketID) ([]ports.MarketHolding, error) {
	e.asked = append(e.asked, string(owner)+" "+string(mode)+" "+string(market))

	return []ports.MarketHolding{{
		Market: "0xm", Token: "t-yes", Shares: dec("20"), Cost: dec("10.2"), RestingShares: dec("5"), Resting: dec("2"),
		Workflows: []ports.MarketHolder{
			{WorkflowID: "wf-1", Name: "near v1", Shares: dec("20"), Cost: dec("10.2")},
			{WorkflowID: "wf-2", Name: "near long", Deleted: true, RestingShares: dec("5"), Resting: dec("2")},
		},
	}}, nil
}

func (e *exposures) MarketRoom(_ context.Context, owner domain.UserID, mode domain.TradingMode, market domain.MarketID) (ports.MarketRoom, error) {
	e.asked = append(e.asked, string(owner)+" "+string(mode)+" "+string(market))

	r := ports.MarketRoom{Mode: mode, Market: market, Held: dec("10.2"), Resting: dec("2"), Used: dec("12.2")}
	if mode == domain.ModeLive {
		r.Cap, r.HasCap, r.Left = dec("40"), true, dec("27.8")
	}

	return r, nil
}

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

// holdingsHost is the host of code run by alice's workflow w.
func holdingsHost(t *testing.T, e ports.Exposures, w string) ports.CodeHost {
	t.Helper()

	r := &runner{}
	s := code.New(compiler{}, r, code.Data{Exposures: e})

	_, err := s.Call(context.Background(), ports.CodeCall{
		Owner: "alice", Source: "src", Export: "run", Execution: ports.CodeExecution{ID: "e-1", WorkflowID: w},
	})
	require.NoError(t, err)

	return r.job.Host
}

func TestHoldings(t *testing.T) {
	t.Parallel()

	t.Run("what all the owner's workflows hold, in the run's mode", func(t *testing.T) {
		t.Parallel()

		e := &exposures{}

		answer, err := ask(t, holdingsHost(t, e, "wf-paper"), "holdings.list", `{}`)
		require.NoError(t, err)
		assert.JSONEq(t, `[{
			"mode": "paper", "marketId": "0xm", "tokenId": "t-yes",
			"shares": "20", "cost": "10.20", "restingShares": "5", "resting": "2.00",
			"workflows": [
				{"id": "wf-1", "name": "near v1", "deleted": false, "shares": "20", "cost": "10.20", "restingShares": "0", "resting": "0.00"},
				{"id": "wf-2", "name": "near long", "deleted": true, "shares": "0", "cost": "0.00", "restingShares": "5", "resting": "2.00"}
			]
		}]`, answer)

		_, err = ask(t, holdingsHost(t, e, "wf-live"), "holdings.list", `{"market":"0xm"}`)
		require.NoError(t, err)
		assert.Equal(t, []string{"alice paper ", "alice live 0xm"}, e.asked)
	})

	t.Run("the cap on a market, and what is left", func(t *testing.T) {
		t.Parallel()

		e := &exposures{}

		answer, err := ask(t, holdingsHost(t, e, "wf-live"), "holdings.cap", `{"market":"0xm"}`)
		require.NoError(t, err)
		assert.JSONEq(t, `{"mode": "live", "marketId": "0xm", "cap": "40.00", "held": "10.20", "resting": "2.00",
			"used": "12.20", "left": "27.80"}`, answer)

		answer, err = ask(t, holdingsHost(t, e, "wf-paper"), "holdings.cap", `{"market":"0xm"}`)
		require.NoError(t, err)
		assert.JSONEq(t, `{"mode": "paper", "marketId": "0xm", "cap": null, "held": "10.20", "resting": "2.00",
			"used": "12.20", "left": null}`, answer, "no cap set on paper")
	})

	t.Run("what it refuses", func(t *testing.T) {
		t.Parallel()

		host := holdingsHost(t, &exposures{}, "wf-1")

		for name, want := range map[[2]string]string{
			{"holdings.cap", `{}`}:                        "give a market's condition ID, 0x…",
			{"holdings.cap", `{"market":"will-it"}`}:      "give a market's condition ID, 0x…",
			{"holdings.list", `{"market":"will-it"}`}:     "market is a condition ID, 0x…",
			{"holdings.list", `{"market":["0xm"]}`}:       "these are not the arguments it takes",
			{"holdings.cap", `{"market":"0xm","x":true}`}: "",
		} {
			_, err := ask(t, host, name[0], name[1])
			if want == "" {
				assert.NoError(t, err, name)
				continue
			}

			require.Error(t, err, name)
			assert.Contains(t, err.Error(), want, name)
		}

		_, err := ask(t, holdingsHost(t, nil, "wf-1"), "holdings.list", `{}`)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot be read on this server")
	})
}
