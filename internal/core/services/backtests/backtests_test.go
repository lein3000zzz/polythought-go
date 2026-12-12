package backtests

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
	"github.com/lein3000zzz/polythought-go/internal/core/engine"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/httpreq"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/logic"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/output"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/telegram"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/trading"
	"github.com/lein3000zzz/polythought-go/internal/core/nodes/triggers"
)

// chain is a workflow of nodes one after the other, the first its trigger.
func chain(nodes ...domain.NodeSpec) domain.Workflow {
	w := domain.Workflow{ID: "wf", OwnerID: "u1", Name: "Backtested", Nodes: nodes, Version: 3}

	for i := 1; i < len(nodes); i++ {
		w.Connections = append(w.Connections, domain.Connection{
			From: nodes[i-1].ID, FromPort: engine.DefaultPort, To: nodes[i].ID, ToPort: engine.DefaultPort,
		})
	}

	return w
}

func daily() domain.NodeSpec {
	return domain.NodeSpec{ID: "every", Type: triggers.ScheduleType, Params: map[string]any{"mode": "every", "interval": "24h"}}
}

func buy(dollars string) domain.NodeSpec {
	return domain.NodeSpec{ID: "buy", Type: trading.PlaceOrderType, Params: map[string]any{
		"from": trading.FromSettings, "tokenId": "yes", "side": "buy", "price": "0.50", "dollars": dollars,
	}}
}

func TestBacktestOfAWeekWithTheArchiveOff(t *testing.T) {
	w := newWorld(t)
	w.market.archiveOff = true

	// Its price climbs a cent a day from 0.40.
	w.market.price = func(token domain.TokenID, at time.Time) decimal.Decimal {
		return d("0.40").Add(d("0.01").Mul(decimal.NewFromInt(int64(at.Sub(june1) / day))))
	}

	b := w.backtest(t, chain(daily(), buy("10"),
		domain.NodeSpec{ID: "tell", Type: telegram.SendType, Params: map[string]any{"message": "Bought"}},
		domain.NodeSpec{ID: "hook", Type: output.WebhookType, Params: map[string]any{"url": "https://example.com/hook"}},
	), june1, june1.Add(7*day))

	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)
	require.NotNil(t, b.Summary)

	s := b.Summary
	assert.Equal(t, 7, s.Runs, "it fired once a day, from the start")
	assert.Equal(t, 7, s.Orders)
	assert.Equal(t, 7, s.Fills)
	assert.Equal(t, 5*time.Minute, s.Grain, "9 days back, prices are kept 5 minutes apart")
	assert.True(t, flagged(s, domain.FlagAssumedFill, "buy"), "with nothing recorded or traded, it filled at the price and the spread")
	assert.True(t, flagged(s, domain.FlagNoTrades, ""), "and says the archive was off")

	// Each day's $10 bought at the price known then plus the 2¢ spread. A price is known only
	// once its 5-minute bucket ended, so each run sees the day before's: 0.42 on the first two
	// days, as the price before June 1 was 0.40 too, and 0.47 on the seventh.
	runs := w.runs.all()
	require.Len(t, runs, 7)

	spent := d("0")
	shares := d("0")

	for i, e := range runs {
		require.NotNil(t, e.Test)
		assert.Equal(t, b.ID, e.Test.Backtest, "each run is the backtest's")
		assert.Equal(t, june1.Add(time.Duration(i)*day), e.StartedAt, "at its simulated time")

		require.Len(t, e.Test.Account.Orders, 1, "the order it placed, and no other")
		o := e.Test.Account.Orders[0]
		require.Equal(t, domain.OrderFilled, o.Status, o.Reason)

		price := d("0.42").Add(d("0.01").Mul(decimal.NewFromInt(int64(max(i-1, 0)))))
		assert.True(t, price.Equal(o.Fills[0].Price), "day %d filled at %s", i, o.Fills[0].Price)

		got, dollars, _ := o.Totals()
		spent, shares = spent.Add(dollars), shares.Add(got)
	}

	assert.True(t, d("1000").Sub(spent).Equal(s.Cash), "cash %s, spent %s", s.Cash, spent)

	// Valued at the last price known at the end, with no spread: 0.46, June 7's. June 8's 0.47
	// is stamped at midnight, the end, and its bucket had not ended.
	assert.True(t, s.Cash.Add(shares.Mul(d("0.46"))).Equal(s.EndEquity), "end equity %s", s.EndEquity)
	assert.True(t, s.EndEquity.Sub(d("1000")).Equal(s.PnL))

	// Nothing reached the outside.
	assert.Empty(t, w.out.orders, "no order reached the trading service")
	assert.Empty(t, w.out.messages, "no Telegram message was sent")
	assert.Empty(t, w.out.posts, "no webhook was posted")

	// What it would have sent is on each run's record.
	assert.Len(t, runs[0].Test.Sent, 2)

	// An equity point an hour while it held something, and the end's: of one time, the last.
	points, err := w.repo.Equity(context.Background(), b.ID)
	require.NoError(t, err)
	require.Len(t, points, 7*24+1, "each hour of the seven days, and the end")
	assert.Equal(t, june1, points[0].At)
	assert.True(t, d("990.004").Equal(points[0].Cash), "the first hour's last: after its run, %s", points[0].Cash)
	assert.Equal(t, june1.Add(time.Hour), points[1].At, "valued as the hour came, as it held shares")
	assert.Equal(t, june1.Add(7*day), points[7*24].At)
	assert.True(t, s.EndEquity.Equal(points[7*24].Equity))

	// Its report: seven buys of one outcome, one trade still open, its profit not yet
	// realized.
	rep, err := w.repo.Report(context.Background(), b.ID)
	require.NoError(t, err)
	require.NotNil(t, rep, "kept as it ended")
	require.Len(t, rep.Trades, 1)
	assert.True(t, rep.Trades[0].Open())
	assert.True(t, shares.Equal(rep.Trades[0].Held))
	assert.Equal(t, 1, rep.TradeStats.Open)
	assert.Zero(t, rep.TradeStats.Closed)
	assert.True(t, rep.PnL.Realized.IsZero())
	assert.True(t, rep.PnL.Unrealized.Equal(s.PnL), "unrealized %s, all of the P&L %s", rep.PnL.Unrealized, s.PnL)
	assert.True(t, rep.PnL.Total.Equal(s.PnL))
	assert.Equal(t, 7, rep.Runs.Succeeded)
	assert.Equal(t, []domain.SentTally{{NodeID: "hook", Kind: domain.SentWebhook, Count: 7}, {NodeID: "tell", Kind: domain.SentTelegram, Count: 7}}, rep.Sent)
	assert.Equal(t, 7, rep.OrdersKept)
	assert.True(t, rep.Exposure.Dollars.Equal(d("1000").Sub(s.Cash)), "every buy held at once, fees and all: %s", rep.Exposure.Dollars)
	assert.Equal(t, june1.Add(6*day), rep.Exposure.At)
}

func TestBacktestWaitMovesTheClock(t *testing.T) {
	w := newWorld(t)

	hourly := domain.NodeSpec{ID: "every", Type: triggers.ScheduleType, Params: map[string]any{"mode": "every", "interval": "1h"}}
	wait := domain.NodeSpec{ID: "wait", Type: logic.WaitType, Params: map[string]any{"for": "90m"}}
	log := domain.NodeSpec{ID: "log", Type: "output.log"}

	start := time.Now()
	b := w.backtest(t, chain(hourly, wait, log), june1, june1.Add(6*time.Hour))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	assert.Less(t, time.Since(start), 10*time.Second, "nothing really waited")

	runs := w.runs.all()
	require.Len(t, runs, 3, "at 0h, then 2h and 4h: each wait of 90m passed over the hour after it")

	for i, e := range runs {
		begin := june1.Add(time.Duration(2*i) * time.Hour)
		assert.Equal(t, begin, e.StartedAt)
		assert.Equal(t, domain.ExecutionSucceeded, e.Status, e.Error)
		assert.Equal(t, begin.Add(90*time.Minute), e.FinishedAt, "the wait moved its clock on, 90m")
	}

	assert.True(t, flagged(b.Summary, domain.FlagDropped, "every"), "the hours passed over are flagged")
}

func TestBacktestWaitPastThePeriodStopsTheRun(t *testing.T) {
	w := newWorld(t)

	wait := domain.NodeSpec{ID: "wait", Type: logic.WaitType, Params: map[string]any{"for": "6h"}}

	b := w.backtest(t, chain(daily(), wait, domain.NodeSpec{ID: "log", Type: "output.log"}), june1, june1.Add(2*time.Hour))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	runs := w.runs.all()
	require.Len(t, runs, 1)
	assert.Equal(t, domain.ExecutionCancelled, runs[0].Status, "its period ended while it waited")
	assert.Contains(t, runs[0].Error, "period ends")
	assert.Equal(t, june1.Add(2*time.Hour), b.Progress.At)
}

func TestBacktestSkipsAndRunsLive(t *testing.T) {
	w := newWorld(t)

	get := domain.NodeSpec{ID: "get", Type: httpreq.RequestType, Params: map[string]any{
		"url": "https://example.com/read", engine.InBacktests: engine.BacktestLive,
	}}
	post := domain.NodeSpec{ID: "post", Type: httpreq.RequestType, Params: map[string]any{
		"method": "POST", "url": "https://example.com/write", engine.InBacktests: engine.BacktestSkip,
	}}

	b := w.backtest(t, chain(daily(), get, post, domain.NodeSpec{ID: "log", Type: "output.log"}), june1, june1.Add(2*day))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	require.Len(t, w.out.requests, 2, "the live node read today, once a run")
	assert.Equal(t, "GET", w.out.requests[0].Method)

	runs := w.runs.all()
	require.Len(t, runs, 2)

	for _, r := range runs[0].Runs {
		if r.NodeID == "post" {
			assert.Equal(t, domain.NodeRunSucceeded, r.Status)
			assert.Equal(t, map[string]int{engine.DefaultPort: 1}, r.Output, "the skipped node's item went on")
		}

		if r.NodeID == "log" {
			assert.Equal(t, domain.NodeRunSucceeded, r.Status, "and reached the node after it")
		}
	}

	assert.True(t, flagged(b.Summary, domain.FlagLive, "get"))
	assert.True(t, flagged(b.Summary, domain.FlagSkipped, "post"))
}

func TestBacktestRunCap(t *testing.T) {
	w := newWorld(t)
	w.settings.MaxRuns = 3

	b := w.backtest(t, chain(daily(), buy("10")), june1, june1.Add(7*day))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	assert.Equal(t, 3, b.Summary.Runs)
	assert.Len(t, w.runs.all(), 3)
	assert.Contains(t, b.Summary.Stopped, "the most runs a backtest may have, 3")
	assert.Equal(t, june1.Add(2*day), b.Progress.At, "it stopped where it reached the cap")
}

func TestBacktestPeriodCaps(t *testing.T) {
	w := newWorld(t)
	w.workflow = new(chain(daily(), buy("10")))

	for name, ask := range map[string]Ask{
		"longer than the most": {From: june1.Add(-100 * day), To: june1},
		"in the future":        {From: june1, To: now.Add(day)},
		"backwards":            {From: june1, To: june1.Add(-day)},
		"before the history":   {From: time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2021, 2, 1, 0, 0, 0, 0, time.UTC)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := w.svc.Start(context.Background(), user(), "wf", ask)
			assert.ErrorIs(t, err, domain.ErrInvalidInput)
		})
	}

	w.settings.On = false
	_, err := w.svc.Start(context.Background(), user(), "wf", Ask{From: june1, To: june1.Add(day)})
	assert.ErrorIs(t, err, domain.ErrBacktestsOff)
}

func TestBacktestQuestionTimesOutUnanswered(t *testing.T) {
	w := newWorld(t)

	ask := domain.NodeSpec{ID: "ask", Type: telegram.AskType, Params: map[string]any{"timeout": "2h"}}
	late := domain.NodeSpec{ID: "late", Type: "output.log"}
	wf := chain(daily(), ask)
	wf.Nodes = append(wf.Nodes, late)
	wf.Connections = append(wf.Connections, domain.Connection{From: "ask", FromPort: telegram.TimeoutPort, To: "late", ToPort: engine.DefaultPort})

	b := w.backtest(t, wf, june1, june1.Add(day))
	require.Equal(t, domain.BacktestSucceeded, b.Status, b.Error)

	runs := w.runs.all()
	require.Len(t, runs, 1)

	e := runs[0]
	assert.Equal(t, domain.ExecutionSucceeded, e.Status, e.Error)
	assert.Equal(t, june1.Add(2*time.Hour), e.FinishedAt, "nobody answered: it timed out at its end, on the simulated clock")

	reached := false
	for _, r := range e.Runs {
		reached = reached || r.NodeID == "late" && r.Status == domain.NodeRunSucceeded
	}

	assert.True(t, reached, "its items went on through timeout")
	assert.Empty(t, w.out.messages, "nothing was asked, nor reminded")
	require.NotEmpty(t, e.Test.Sent)
	assert.Equal(t, domain.SentQuestion, e.Test.Sent[0].Kind, "the question is kept as would have sent")
}
