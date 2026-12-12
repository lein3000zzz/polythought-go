package backtests

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
)

func pt(at time.Time, equity string) domain.EquityPoint {
	return domain.EquityPoint{At: at, Cash: d(equity), Equity: d(equity)}
}

func TestCurveKeepsEachBucketsLastHighAndLow(t *testing.T) {
	c := newCurve(june1, 7*day)
	require.Equal(t, time.Hour, c.bucket)

	c.add(pt(june1, "100"))
	c.add(pt(june1.Add(10*time.Minute), "120")) // the hour's high
	c.add(pt(june1.Add(20*time.Minute), "90"))  // its low
	c.add(pt(june1.Add(30*time.Minute), "105"))
	c.add(pt(june1.Add(50*time.Minute), "101")) // its last
	assert.Empty(t, c.finished(), "the hour is not over")

	c.add(pt(june1.Add(time.Hour), "102"))
	assert.Equal(t, []domain.EquityPoint{
		pt(june1.Add(10*time.Minute), "120"), pt(june1.Add(20*time.Minute), "90"), pt(june1.Add(50*time.Minute), "101"),
	}, c.finished(), "the high, the low and the last, in time order")

	c.add(pt(june1.Add(3*time.Hour), "99"))
	assert.Len(t, c.finished(), 4, "an hour of one valuation keeps it once")
	assert.Equal(t, pt(june1.Add(3*time.Hour), "99"), c.points()[4], "and the hour now is among the points")

	t.Run("of one time, the last", func(t *testing.T) {
		c := newCurve(june1, day)
		c.add(pt(june1, "100"))
		c.add(pt(june1, "98")) // after a run at the same moment
		c.add(pt(june1.Add(time.Minute), "99"))
		assert.Equal(t, []domain.EquityPoint{pt(june1, "98"), pt(june1.Add(time.Minute), "99")}, c.points())
	})

	t.Run("its drawdown is the one at every valuation", func(t *testing.T) {
		all := []domain.EquityPoint{
			pt(june1, "100"), pt(june1.Add(5*time.Minute), "130"), pt(june1.Add(10*time.Minute), "110"),
			pt(june1.Add(70*time.Minute), "80"), pt(june1.Add(80*time.Minute), "95"), pt(june1.Add(3*time.Hour), "140"),
		}

		c := newCurve(june1, day)
		for _, p := range all {
			c.add(p)
		}

		assert.Equal(t, drawdownOf(all), drawdownOf(c.points()))
		assert.True(t, d("50").Equal(drawdownOf(c.points()).Dollars))
	})

	t.Run("a long period has wider buckets", func(t *testing.T) {
		assert.Equal(t, time.Hour, bucketFor(90*day))
		assert.Equal(t, 2*time.Hour, bucketFor(180*day))
		assert.Equal(t, 4*time.Hour, bucketFor(365*day))
		assert.LessOrEqual(t, 365*day/bucketFor(365*day), time.Duration(maxBuckets))
	})

	t.Run("the next edge", func(t *testing.T) {
		c := newCurve(june1, day)
		assert.Equal(t, june1.Add(time.Hour), c.next(june1))
		assert.Equal(t, june1.Add(2*time.Hour), c.next(june1.Add(90*time.Minute)))
		assert.Equal(t, june1, c.next(june1.Add(-time.Minute)))
	})
}

func TestDrawdown(t *testing.T) {
	h := func(n int) time.Time { return june1.Add(time.Duration(n) * time.Hour) }

	t.Run("from its high to its low, and back", func(t *testing.T) {
		dd := drawdownOf([]domain.EquityPoint{
			pt(h(0), "1000"), pt(h(1), "1100"), pt(h(2), "990"), pt(h(3), "880"), pt(h(4), "1050"), pt(h(5), "1100"),
			pt(h(6), "1200"),
		})

		assert.True(t, d("220").Equal(dd.Dollars), "%s", dd.Dollars)
		assert.True(t, d("20").Equal(dd.Percent), "of the high, %s", dd.Percent)
		assert.True(t, d("1100").Equal(dd.High))
		assert.True(t, d("880").Equal(dd.Low))
		assert.Equal(t, h(1), dd.Start)
		assert.Equal(t, h(3), dd.Bottom)
		assert.Equal(t, h(5), dd.End, "back at its high")
	})

	t.Run("never back", func(t *testing.T) {
		dd := drawdownOf([]domain.EquityPoint{pt(h(0), "1000"), pt(h(1), "900"), pt(h(2), "950")})
		assert.True(t, d("100").Equal(dd.Dollars))
		assert.Equal(t, h(0), dd.Start)
		assert.True(t, dd.End.IsZero())
	})

	t.Run("the deeper of two", func(t *testing.T) {
		dd := drawdownOf([]domain.EquityPoint{
			pt(h(0), "1000"), pt(h(1), "950"), pt(h(2), "1000"), pt(h(3), "2000"), pt(h(4), "1800"), pt(h(5), "1900"),
		})
		assert.True(t, d("200").Equal(dd.Dollars))
		assert.True(t, d("10").Equal(dd.Percent))
		assert.Equal(t, h(3), dd.Start)
		assert.True(t, dd.End.IsZero(), "the deeper one never got back")
	})

	t.Run("a deeper fall from the same high keeps its start", func(t *testing.T) {
		dd := drawdownOf([]domain.EquityPoint{pt(h(0), "100"), pt(h(1), "90"), pt(h(2), "95"), pt(h(3), "60"), pt(h(4), "100")})
		assert.True(t, d("40").Equal(dd.Dollars))
		assert.Equal(t, h(0), dd.Start)
		assert.Equal(t, h(3), dd.Bottom)
		assert.Equal(t, h(4), dd.End)
	})

	t.Run("from the last of equal highs", func(t *testing.T) {
		dd := drawdownOf([]domain.EquityPoint{pt(h(0), "100"), pt(h(1), "100"), pt(h(2), "80")})
		assert.Equal(t, h(1), dd.Start)
	})

	t.Run("none", func(t *testing.T) {
		assert.Equal(t, domain.Drawdown{}, drawdownOf(nil))
		assert.True(t, drawdownOf([]domain.EquityPoint{pt(h(0), "100"), pt(h(1), "120")}).Dollars.IsZero())
	})
}

// order is a filled order of one fill, as the ledger keeps it.
func order(token domain.TokenID, side domain.Side, typ domain.OrderType, price, shares, fee string, at time.Time) domain.PlacedOrder {
	p, s := d(price), d(shares)

	return domain.PlacedOrder{
		OrderRequest: domain.OrderRequest{
			MarketID: domain.MarketID("m-" + string(token)), TokenID: token, Side: side, Type: typ, Price: p, Shares: s,
			NodeID: "buy", ExecutionID: "e1",
		},
		ID: domain.OrderID("o-" + at.Format("150405")), Status: domain.OrderFilled, CreatedAt: at,
		Fills: []domain.OrderFill{{Price: p, Shares: s, Dollars: p.Mul(s), Fee: d(fee), At: at}},
	}
}

func TestTradesOf(t *testing.T) {
	h := func(n int) time.Time { return june1.Add(time.Duration(n) * time.Hour) }
	buy, sell := domain.SideBuy, domain.SideSell

	t.Run("a sale closes a trade", func(t *testing.T) {
		b := tradesOf([]domain.PlacedOrder{
			order("yes", buy, domain.OrderFOK, "0.40", "100", "0.5", h(0)),
			order("yes", sell, domain.OrderFOK, "0.60", "100", "0.3", h(2)),
		}, nil)

		require.Len(t, b.trades, 1)
		tr := b.trades[0]
		assert.Equal(t, h(0), tr.Opened)
		assert.Equal(t, h(2), tr.Closed)
		assert.Equal(t, domain.ClosedBySale, tr.ClosedBy)
		assert.True(t, d("40.5").Equal(tr.Cost), "its price and fee, %s", tr.Cost)
		assert.True(t, d("59.7").Equal(tr.Proceeds), "less the fee, %s", tr.Proceeds)
		assert.True(t, d("0.8").Equal(tr.Fees))
		assert.True(t, d("19.2").Equal(tr.PnL), "%s", tr.PnL)
		assert.True(t, d("19.2").Equal(b.realized))
		assert.True(t, b.unrealized.IsZero())
		assert.True(t, d("0.8").Equal(b.fees))
		assert.True(t, d("40.5").Equal(b.exposure.Dollars))
		assert.Equal(t, h(0), b.exposure.At)
	})

	t.Run("partial sales stay one trade until nothing is held", func(t *testing.T) {
		b := tradesOf([]domain.PlacedOrder{
			order("yes", buy, domain.OrderFOK, "0.50", "100", "0", h(0)),
			order("yes", buy, domain.OrderFOK, "0.30", "100", "0", h(1)), // average 0.40
			order("yes", sell, domain.OrderFOK, "0.60", "50", "0", h(2)),
			order("yes", sell, domain.OrderFOK, "0.20", "150", "0", h(3)),
		}, nil)

		require.Len(t, b.trades, 1)
		tr := b.trades[0]
		assert.True(t, d("200").Equal(tr.Bought))
		assert.True(t, d("200").Equal(tr.Sold))
		assert.Equal(t, h(3), tr.Closed)
		// 30 + 30 in, 80 out: 50 shares at 0.60 made 10 over their 0.40, 150 at 0.20 lost 30.
		assert.True(t, d("-20").Equal(tr.PnL), "%s", tr.PnL)
		assert.True(t, d("-20").Equal(b.realized))
		assert.True(t, d("80").Equal(b.exposure.Dollars), "both buys held at once")
		assert.Equal(t, h(1), b.exposure.At)
	})

	t.Run("a payout closes a trade, and a new buy opens another", func(t *testing.T) {
		b := tradesOf([]domain.PlacedOrder{
			order("yes", buy, domain.OrderFOK, "0.40", "100", "0", h(0)),
			order("yes", sell, domain.OrderFOK, "0.50", "40", "0", h(1)),
			order("yes", sell, domain.OrderSettle, "1", "60", "0", h(5)),
			order("no", buy, domain.OrderGTC, "0.70", "10", "0", h(2)),
			order("no", sell, domain.OrderSettle, "0", "10", "0", h(5)),
			order("yes", buy, domain.OrderFOK, "0.90", "10", "0", h(6)),
		}, map[domain.TokenID]decimal.Decimal{"yes": d("0.95")})

		require.Len(t, b.trades, 3)

		yes := b.trades[0]
		assert.Equal(t, domain.ClosedByPayout, yes.ClosedBy)
		assert.Equal(t, h(5), yes.Closed)
		assert.True(t, d("40").Equal(yes.Cost))
		assert.True(t, d("80").Equal(yes.Proceeds), "20 from the sale, 60 paid out")
		assert.True(t, d("40").Equal(yes.PnL))

		no := b.trades[1]
		assert.Equal(t, domain.ClosedByPayout, no.ClosedBy, "paid out at nothing")
		assert.True(t, d("-7").Equal(no.PnL))

		again := b.trades[2]
		assert.True(t, again.Open(), "a buy after it closed opens another")
		assert.True(t, d("10").Equal(again.Held))
		assert.True(t, d("9.5").Equal(again.Value), "at its last price, 0.95")
		assert.True(t, d("0.5").Equal(again.PnL))

		assert.True(t, d("33").Equal(b.realized), "40 and -7, %s", b.realized)
		assert.True(t, d("0.5").Equal(b.unrealized))
	})

	t.Run("what is held with no price counts at nothing", func(t *testing.T) {
		b := tradesOf([]domain.PlacedOrder{
			order("yes", buy, domain.OrderFOK, "0.40", "100", "0", h(0)),
			order("yes", sell, domain.OrderFOK, "0.50", "50", "0", h(1)),
		}, nil)

		tr := b.trades[0]
		assert.True(t, tr.Open())
		assert.True(t, d("50").Equal(tr.Held))
		assert.True(t, tr.Value.IsZero())
		assert.True(t, d("5").Equal(b.realized), "the half sold made 5")
		assert.True(t, d("-20").Equal(b.unrealized), "the half held cost 20, worth nothing")
		assert.True(t, d("-15").Equal(tr.PnL))
	})

	t.Run("realized and unrealized add up to the profit and loss", func(t *testing.T) {
		start := d("1000")
		orders := []domain.PlacedOrder{
			order("a", buy, domain.OrderFOK, "0.33", "77", "0.12", h(0)),
			order("b", buy, domain.OrderFOK, "0.61", "31", "0.07", h(1)),
			order("a", sell, domain.OrderFOK, "0.45", "29", "0.05", h(2)),
			order("b", sell, domain.OrderSettle, "1", "31", "0", h(3)),
			order("a", sell, domain.OrderFOK, "0.29", "13", "0.01", h(4)),
		}
		prices := map[domain.TokenID]decimal.Decimal{"a": d("0.41")}

		cash := start
		for _, o := range orders {
			_, dollars, fees := o.Totals()
			if o.Side == buy {
				cash = cash.Sub(dollars).Sub(fees)
			} else {
				cash = cash.Add(dollars).Sub(fees)
			}
		}

		equity := cash.Add(d("35").Mul(d("0.41")))

		b := tradesOf(orders, prices)
		assert.True(t, equity.Sub(start).Sub(b.realized.Add(b.unrealized)).Abs().LessThan(d("0.000001")),
			"P&L %s, realized %s and unrealized %s", equity.Sub(start), b.realized, b.unrealized)
	})

	t.Run("fills come in the order they happened", func(t *testing.T) {
		// A resting buy placed first fills after a later order's buy, and its sale.
		rest := order("yes", buy, domain.OrderGTC, "0.40", "10", "0", h(0))
		rest.Fills[0].At = h(3)

		b := tradesOf([]domain.PlacedOrder{
			rest,
			order("yes", buy, domain.OrderFOK, "0.50", "10", "0", h(1)),
			order("yes", sell, domain.OrderFOK, "0.60", "10", "0", h(2)),
		}, map[domain.TokenID]decimal.Decimal{"yes": d("0.40")})

		require.Len(t, b.trades, 2)
		assert.True(t, d("1").Equal(b.trades[0].PnL), "bought at 0.50, sold at 0.60")
		assert.Equal(t, h(3), b.trades[1].Opened, "the resting one opened another as it filled")
	})

	t.Run("refused and unfilled orders are no trades", func(t *testing.T) {
		refused := order("yes", buy, domain.OrderFOK, "0.40", "10", "0", h(0))
		refused.Status, refused.Fills = domain.OrderRefused, nil
		assert.Empty(t, tradesOf([]domain.PlacedOrder{refused}, nil).trades)
	})
}

func TestStatsAndMarkets(t *testing.T) {
	tr := func(market domain.MarketID, pnl string, open bool) booked {
		b := booked{BacktestTrade: domain.BacktestTrade{MarketID: market, Question: "Will " + string(market) + "?", PnL: d(pnl), Cost: d("10")}}
		if !open {
			b.Closed = june1
			b.realized = d(pnl)
		} else {
			b.unrealized = d(pnl)
		}

		return b
	}

	trades := []booked{
		tr("m1", "5", false), tr("m1", "3", false), tr("m2", "-6", false), tr("m2", "0", false), tr("m3", "-1", true),
	}

	s := statsOf(trades)
	assert.Equal(t, 4, s.Closed)
	assert.Equal(t, 1, s.Open, "counted apart")
	assert.Equal(t, 2, s.Wins)
	assert.Equal(t, 1, s.Losses, "one closed even is neither")
	assert.True(t, d("50").Equal(s.WinRate), "2 of 4 closed, %s", s.WinRate)
	assert.True(t, d("4").Equal(s.AvgWin))
	assert.True(t, d("-6").Equal(s.AvgLoss))
	assert.True(t, d("-1").Equal(s.OpenPnL))

	assert.Equal(t, domain.TradeStats{}, statsOf(nil), "no trades, no rate")

	m := marketsOf(trades)
	require.Len(t, m, 3)
	assert.Equal(t, domain.MarketID("m1"), m[0].MarketID, "the largest gain or loss first")
	assert.True(t, d("8").Equal(m[0].PnL))
	assert.Equal(t, 2, m[0].Trades)
	assert.True(t, d("20").Equal(m[0].Bought))
	assert.Equal(t, "Will m1?", m[0].Question)
	assert.Equal(t, domain.MarketID("m2"), m[1].MarketID)
	assert.True(t, d("-6").Equal(m[1].Realized))
	assert.Equal(t, 1, m[2].Open)
	assert.True(t, d("-1").Equal(m[2].Unrealized))
}

func TestTally(t *testing.T) {
	var tl tally

	run := func(status domain.ExecutionStatus, nodes []domain.NodeRun, sent ...domain.Sent) domain.Execution {
		return domain.Execution{Status: status, Runs: nodes, Test: &domain.TestRun{Sent: sent}}
	}

	skip := []domain.NodeID{"post"}
	tl.add(run(domain.ExecutionSucceeded, []domain.NodeRun{{NodeID: "post", Status: domain.NodeRunSucceeded}},
		domain.Sent{NodeID: "tell", Kind: domain.SentTelegram}, domain.Sent{NodeID: "hook", Kind: domain.SentWebhook},
		domain.Sent{NodeID: "tell", Kind: domain.SentTelegram}), skip)
	tl.add(run(domain.ExecutionFailed, []domain.NodeRun{{NodeID: "post", Status: domain.NodeRunSkipped}}), skip)
	tl.add(run(domain.ExecutionCancelled, nil, domain.Sent{NodeID: "rec", Kind: domain.SentDataset}), skip)

	assert.Equal(t, domain.RunTally{Total: 3, Succeeded: 1, Failed: 1, Cancelled: 1, Skipped: 1, SkippedNodes: 1}, tl.runs,
		"a node no item reached was not skipped as set")
	assert.Equal(t, []domain.SentTally{
		{NodeID: "tell", Kind: domain.SentTelegram, Count: 2},
		{NodeID: "hook", Kind: domain.SentWebhook, Count: 1},
		{NodeID: "rec", Kind: domain.SentDataset, Count: 1},
	}, tl.sentList())

	assert.Equal(t, []domain.NodeID{"post"}, skippedNodes(domain.Workflow{Nodes: []domain.NodeSpec{
		{ID: "get", Params: map[string]any{engine.InBacktests: engine.BacktestLive}},
		{ID: "post", Params: map[string]any{engine.InBacktests: engine.BacktestSkip}},
		{ID: "log"},
	}}))
}

func TestBuildReport(t *testing.T) {
	h := func(n int) time.Time { return june1.Add(time.Duration(n) * time.Hour) }

	r := buildReport(reportInput{
		startCash: d("1000"), endEquity: d("1010"),
		orders: []domain.PlacedOrder{
			order("yes", domain.SideBuy, domain.OrderFOK, "0.50", "100", "1", h(0)),
			order("yes", domain.SideSell, domain.OrderFOK, "0.61", "100", "0", h(1)),
		},
		points: []domain.EquityPoint{pt(h(0), "1000"), pt(h(1), "1010")},
		names: func(m domain.MarketID, tok domain.TokenID) (string, string) {
			return "Q " + string(m), "O " + string(tok)
		},
	})

	assert.True(t, d("10").Equal(r.PnL.Total))
	assert.True(t, d("1").Equal(r.PnL.Return), "in percent, %s", r.PnL.Return)
	assert.True(t, d("10").Equal(r.PnL.Realized))
	assert.True(t, d("1").Equal(r.PnL.Fees))
	assert.True(t, d("5.1").Equal(r.Exposure.Percent), "51 of 1000, %s", r.Exposure.Percent)
	require.Len(t, r.Trades, 1)
	assert.Equal(t, "Q m-yes", r.Trades[0].Question)
	assert.Equal(t, "O yes", r.Trades[0].Outcome)
	assert.Equal(t, "Q m-yes", r.Markets[0].Question)
	assert.Equal(t, 1, r.TradeStats.Wins)
	assert.Equal(t, 2, r.OrdersKept)
	assert.True(t, r.Drawdown.Dollars.IsZero())
}

func TestTables(t *testing.T) {
	h := func(n int) time.Time { return june1.Add(time.Duration(n) * time.Hour) }

	trades := []domain.BacktestTrade{{
		MarketID: "m1", TokenID: "yes", Question: "=HYPERLINK(1)", Outcome: "Yes", Opened: h(0), Closed: h(2),
		ClosedBy: domain.ClosedBySale, Bought: d("10"), Sold: d("10"), Cost: d("4"), Proceeds: d("6"), PnL: d("2"),
	}, {MarketID: "m2", TokenID: "up", Opened: h(1), Bought: d("5"), Held: d("5"), Value: d("2.5"), PnL: d("0.5")}}

	tt := tradeTable(trades)
	require.Len(t, tt.Rows, 2)
	assert.Equal(t, len(tt.Columns), len(tt.Rows[0]))
	assert.Equal(t, "2026-06-01T02:00:00Z", Cell(tt.Rows[0][1]))
	assert.Empty(t, Cell(tt.Rows[1][1]), "open: no close")
	assert.Equal(t, "true", Cell(tt.Rows[1][3]))

	rows, err := rowsOf(tt)
	require.NoError(t, err)

	var first map[string]any
	require.NoError(t, json.Unmarshal(rows[1], &first))
	assert.Nil(t, first["closed"], "no close is null")
	assert.Equal(t, 0.5, first["pnl"], "a decimal is a number")
	assert.Equal(t, true, first["open"])

	et := equityTable([]domain.EquityPoint{pt(h(0), "500"), pt(h(1), "550")}, d("500"))
	assert.Equal(t, []string{"at", "cash", "equity", "normalized"}, et.Columns)
	assert.Equal(t, "1.1", Cell(et.Rows[1][3]))

	o := order("yes", domain.SideBuy, domain.OrderFOK, "0.40", "10", "0.1", h(0))
	ot := orderTable([]domain.PlacedOrder{o}, trades)
	require.Len(t, ot.Rows, 1)
	assert.Equal(t, len(ot.Columns), len(ot.Rows[0]))

	row := map[string]string{}
	for i, c := range ot.Columns {
		row[c] = Cell(ot.Rows[0][i])
	}

	assert.Equal(t, "Yes", row["outcome"], "named as its trade is")
	assert.Equal(t, "e1", row["run_id"])
	assert.Equal(t, "0.1", row["fees"])
	assert.Equal(t, "4", row["filled_dollars"])
}

func TestDifferences(t *testing.T) {
	a := domain.Backtest{
		WorkflowID: "wf", Workflow: domain.Workflow{Name: "Spreads", Version: 3}, From: june1, To: june1.Add(7 * day),
		Cash: d("1000"), Summary: &domain.BacktestSummary{Grain: 5 * time.Minute},
	}

	assert.Empty(t, differences(a, a))

	b := a
	b.Workflow.Version = 5
	assert.Equal(t, []Difference{{Kind: DiffVersion, Text: "They replay two versions of the workflow: 3 and 5."}}, differences(a, b))

	c := a
	c.WorkflowID, c.Workflow.Name = "wf2", "Momentum"
	c.From, c.To, c.Cash = june1.Add(day), june1.Add(3*day), d("500")
	c.Summary = &domain.BacktestSummary{Grain: time.Minute}

	var kinds []string
	for _, diff := range differences(a, c) {
		kinds = append(kinds, diff.Kind)
	}

	assert.Equal(t, []string{DiffWorkflow, DiffPeriod, DiffLength, DiffCash, DiffGrain}, kinds)
	assert.Contains(t, differences(a, c)[2].Text, "7 days and 2 days")
	assert.Contains(t, differences(a, c)[3].Text, "$1000.00 and $500.00")

	e := a
	e.From, e.To = june1.Add(day), june1.Add(8*day)
	assert.Len(t, differences(a, e), 1, "the same length, but another period")
}
