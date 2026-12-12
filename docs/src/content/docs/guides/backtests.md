---
title: Backtests
description: Replay a workflow over a past period, on a simulated clock, and see what it would have done.
---

A backtest replays one of your workflows over a past period. Its schedules fire as they
would have, its nodes read data as it was then, and its orders fill on paper against what
really traded. Nothing reaches the outside: no order goes to Polymarket, no message is sent,
no row is written. At the end you get a report of what it came to, and every run it made,
which you can open like any execution.

A backtest runs the workflow **as saved**. Save your changes first: the editor will not
backtest a draft.

## In the editor

Press **Backtest** at the top of the editor.

1. Give the period: when it starts, and when it ends. It must end by now, and be no longer
   than your server allows, 90 days unless an admin set otherwise.
2. Give the starting cash, or leave it for what a paper account starts with.
3. Press **Start backtest**.

It runs on the server in the background. You can close the dialog and come back: it shows
your latest backtest. One of yours runs at a time; the rest wait their turn. **Cancel**
stops one where it is, keeping what it came to so far.

At the end, the dialog shows the summary and what the backtest flagged, and **Open the
report** takes you to its report. **Runs** lists every run it made, at its simulated time:
open one to see it on the canvas, as you would an execution. Its record says what it would
have sent and which orders it placed or changed.

## Your backtests

**Backtests**, in the bar at the top, lists every backtest of yours, of every workflow, the
newest first: its status, workflow, period, starting cash and profit or loss. A workflow's
own list is at **All its backtests** in its Backtest dialog. One that waits or runs is read
again every two seconds until it ends. Open one for its report.

## What is simulated

**One clock.** A backtest has a simulated clock, and everything goes by it: every node's
"now", the `Date` your code and expressions see, your schedules, and **Wait**, which moves
the clock on instead of waiting. A backtest of a month takes minutes, not a month.

**Triggers.**

| Trigger | In a backtest |
| --- | --- |
| Schedule | Fires at every time in the period, by its own settings. A time that comes while a run is still going, in a Wait say, is passed over, as a real schedule drops it. |
| Market activity | Fires on its tokens' past events, each once it was known. See **Market activity** below. |
| Wallet activity | Fires on the trades its traders made in the period. See **Wallet activity** below. |
| Order activity | Fires on what happens to the backtest's own orders: a resting order filling, cancelled or expired, at the simulated time it happens. |
| Manual | Never fires. A workflow with only a Manual trigger cannot be backtested. |
| Inbound webhook, Telegram, plugins' triggers | Cannot be backtested: what starts them cannot be replayed. |

A workflow may have several of these. Their events go in time order, on the one clock, one
run after another. At the same moment, Order activity goes first, then the other triggers in
the workflow's order. An event that comes while a run is still going, in a Wait say, starts
its run once that run ends, and this is flagged: live, it would start a run at once, beside
the other. A schedule's time that comes then is passed over, as above.

**Money.** The backtest has a paper account of its own, its starting cash in it. Your
workflow's sizing and caps (Copy sizing, Risk guard) work against that account. Holdings in
a market that resolves during the period pay out $1 or $0 a share at the moment it closed.
At the end, what is still held counts at its last price known then.

Copy sizing's proportional buys need a trader's portfolio value. What it was then is not
known, so a backtest takes it as it is now, once, for the whole backtest, and flags it.
Copy sizing's sells read the trader's positions, which a backtest rebuilds as they were
then: see **Rebuilt positions** below.

**Never sent.** Telegram messages and questions, webhooks, HTTP requests that change
something, and Record are kept as "would have sent" on each run. Nobody answers a question
in a backtest: it times out at its end, and its items go on through timeout.

**Memory.** Only new, Throttle, Consensus and plugins' stores remember across the backtest's
runs, starting empty. Your workflow's own memory is not read or changed.

A backtest is many [test runs](/docs/guides/test-runs/) of the same workflow in a row, sharing
one sandbox: what a test run changes and keeps, a backtest does too.

## What nodes read

Polymarket's data is as it is now. A backtest hides what was not known yet:

- **Markets** show only once they had started. Until a market actually closed, it reads as
  open, its outcomes at their prices then. Its result shows only after its close.
- **Price history and trades** stop at the simulated time. A price shows only once its
  bucket has ended, at the time Polymarket stamped it. See **Prices' grain** below. The
  settlement point Polymarket puts at the end of a resolved market's history is dropped.
- **Order books** are the best bid and ask Polythought recorded then, where it recorded
  them (see **Config → Recorded quotes**). Elsewhere a book is made of the historical price
  and the assumed spread, its sizes unknown, and flagged.
- **Your account** (Balance, Positions, Orders, and code's `positions.list`) is the
  backtest's account, for your own wallets.
- **Anyone else's positions** are rebuilt from their trades up to then, and flagged. See
  **Rebuilt positions** below. A market's holders, asked for without a wallet, are known
  only as they are now, so a backtest refuses to read them.
- **Read dataset** sees only the rows recorded before the simulated time.
- **The weather nodes** read the weather as it was: see **Weather** below.
- **Code and custom nodes** read through the same rules, and their `Date` is the simulated
  time.

**Prices' grain.** Polymarket keeps prices a minute apart for the last 7 days, 5 minutes
apart for 60, 30 minutes apart for 90, and 3 hours apart beyond. A backtest goes by the
finest kept for its period, and its summary says which.

Each price is stamped at the start of its bucket, and Polymarket does not say whether it is
the price at that moment or one from the bucket. So a backtest takes a price as known only
once its bucket has ended. It lags by up to one bucket, and never sees a price early. This
holds wherever a backtest reads a price: markets' outcome prices, books made of the price,
fills, resting orders reached by the price, the value of what is held, and Market
activity's events made of the price. The dialog says the grain and the lag, as **Prices
every**.

## Market activity

A Market activity trigger fires on its tokens' past events, each at the moment it was
known. Its batch window goes by the simulated clock: the windows are counted from the
period's start, and the events of one window start one run at its end, as live. A run takes
the window's newest 500 events, as live.

Each kind of event comes from its own past:

| Event | Where it comes from |
| --- | --- |
| trade | The market's past trades, from the trade archive, each at its time. Only trades on its tokens count. |
| quote | The price history at the backtest's grain. It fires when the price changes, once the price's bucket has ended. Its best bid and ask are the ones Polythought recorded then, where it did; else the price and the assumed spread, flagged. It also has the `price`, and the `grain`, like `5m`. |
| tick | Live, a tick says a market's tick size changed. Polymarket makes it 0.001 once a book's price goes over 0.96 or under 0.04. A backtest fires a tick the first time the price history goes past those limits, with `tickSize` 0.001, the `price` and the `grain`. It is flagged as worked out. |
| book | The best bid and ask Polythought recorded, each time they changed. Where nothing was recorded, a book made of the price and the assumed spread, as a book read in a backtest is, flagged. Its `grain` says so. |
| resolution | The market's actual close, the moment its payouts go by, with the outcome that won. |

Trade events need the **trade archive**. Without it, a backtest with them does not start.
While an admin has it off, or it does not hold the market's trades for the period, the
backtest stops and says so. The archive reads a market the first time a backtest asks for
it: if it is still reading, start the backtest again later.

Books are made of the price, not refused, where nothing was recorded. They are then the
same books the workflow's own reads and fills see, so its events and reads agree. Most
tokens were never recorded, and refusing would leave book events unusable.

## Wallet activity

A Wallet activity trigger fires on the trades its traders made in the period. They come
from Polymarket's Data API, which keeps a wallet's past trades:

- A trader's fills are grouped into trades as live: a transaction's fills of one outcome
  and side make one trade, their shares and dollars summed, at their average price. Their
  `role` is null: the Data API does not say whether they took or made.
- The trigger's own settings filter them as live: only traders whose row is on, the sides
  it follows, and trades of at least its least dollars.
- Each trade starts its run two seconds after it happened, as live Wallet activity starts
  about two seconds after. So a copy never fills against the very trade it copies. Trades
  of the same moment start one run together.
- Catch up within does not apply: nothing is missed in the past.

A backtest reads a trader's trades a day at a time, a page of 1,000 at a time, in turn
with your other reads of Polymarket and within its rate limit. Each day it read is shared
with every backtest on the server once that day is over.

## Rebuilt positions

Polymarket says what a wallet holds now, not what it held then. So wherever a backtest's
nodes read someone else's positions (Copy sizing's sells, an AI agent's tools, code and
plugins), it rebuilds them from that wallet's trades up to the simulated time:

- the shares of each outcome: what they bought, less what they sold;
- the average price of what they hold, a sell taking shares off at that average;
- what they realized, and the value at the last price known then.

It reads their trades from their first, up to 100,000 fills before the period, and the
period's as the clock comes to them. A position they sold out of is not there, as live.

Each read is flagged **reconstructed**, saying what trades do not show:

- shares sent to or from the wallet;
- shares made from cash by a split, or turned back into cash by a merge;
- redemptions, which pay out a resolved market's shares, so rebuilt positions keep them;
- trades further back than a backtest reads, when the trader has more.

Where they sold more than their trades show them buying, the flag says so too.

## Weather

**Weather forecast** gives the forecast as the models' runs issued it then, from
[Open-Meteo's Previous Runs](https://open-meteo.com/en/docs/previous-runs-api). Open-Meteo
keeps each hour as the models forecast it 0 to 7 whole days before. For each hour, a
backtest takes the latest of those that was out by the simulated time: a run counts as out
16 hours after it started. Most runs are out within 10 hours, and an hour between a model's
steps may be read off the run after. So a backtest's forecast is up to a day older than the
newest one out then, never newer.

- Each day's high and low is the highest and lowest of its hours in the city's time zone,
  or the place's own, as the node gives them live. A day missing an hour has no high or
  low for that model.
- It reaches today and the 5 days after, and the 6th from about 15:00 on. Later days read
  empty.
- Open-Meteo keeps most models' runs from January 2024, GFS's from March 2021. Some models
  are kept fewer days before an hour: HRRR 1, Météo-France 3, CMA 4, ICON and UKMO 6. Where
  a model has no run kept, it reads empty. With none for any model asked for, the node
  fails, saying so.

**Airport reading** reads the station's reports up to the simulated time, from
aviationweather.gov for the last 30 days and from the
[Iowa Environmental Mesonet's archive](https://mesonet.agron.iastate.edu/request/download.phtml)
before. A report counts once it was out: 10 minutes after it was observed, or when
aviationweather.gov received it, if later. The day's high and low, and their whole degrees,
are made from them as the node makes them live.

The two sources hold the same reports with the same tenths of a degree, read from each
report's T-group, so either gives the same whole degrees. The archive does not keep whether
a report was routine or special, so a backtest takes a report as routine when it came at
one of the station's regular minutes that day, as every routine report does. On a day's
reports of 16 stations on five continents, this told them apart exactly as
aviationweather.gov does.

The summary flags, under **weather**, forecasts from earlier runs, days out of reach, a
model with hours missing, a station with more than 2 hours between routine reports, and
reports from the archive. The weather is read once for every backtest on the server, and
kept.

Two limits remain. Open-Meteo does not say when it got a run, so a run more than 16 hours
late would be read as if it had come on time. The archive does not say when a report came
in, so one sent late is taken as out 10 minutes after it was observed.

## Nodes that cannot look back

Some nodes call or read something outside as it is now: **HTTP request**, **AI agent**,
**Local agent**, **Ask a model**, and **plugins' nodes**. Each has an **In backtests**
setting:

- **refuse**, the default: the backtest does not start, and names the node.
- **live**: it runs as it would now, seeing today, and the backtest flags it. Ask a model
  tells its workers the simulated time, as `now` on each request, so a model that can answer
  as of then may. A Local agent cannot run live: its task waits for your agents, and a
  backtest never waits.
- **skip**: it does not run, and its items go on unchanged out of its first output.

## The fill rules

Each rule is meant to fill no better than the market could have. Where history cannot say,
the backtest assumes the worse side of a spread, and flags it.

**An order that takes from the book** (FOK, FAK, and what of a GTC or GTD crosses at once)
fills only against **real trades that came soon after it**: within the fill window, 5
minutes unless an admin set otherwise.

- Only trades on its side count: a buy fills against trades that bought from the book, a
  sell against trades that sold into it. A trade on the market's other outcome counts at 1
  less its price.
- Only trades **at or better than its price**, at that trade's price, in the order they
  came.
- No more than **the trade's size**. Two of your orders never share one trade: what one
  took is gone for the next.
- A FOK fills wholly or not at all. Each fill pays the taker fee.

Why this is conservative: a real order would have met the book at once. Here it fills only
where someone really traded at that price or better, on the same side, and only as much as
they traded. A trade on the other side, which would flatter a buy by a spread, does not
count.

**An order that rests** (GTC, GTD) waits through the simulated time and fills as trades
come, as paper orders do live:

- Where Polythought recorded the book's depth at its price, it waits behind the shares
  there: a trade at its price fills it only once those are used up.
- Where nothing was recorded, only a trade **through** its price fills it, and the backtest
  flags it.
- It fills at its own price, with no fee. A GTD expires at its time.

**Where there are no past trades**, because the trade archive is off or does not hold the
market's trades for the time:

- An order that takes fills against the best bid or ask Polythought recorded then, up to the
  shares recorded there, or else at the historical price **plus the assumed spread** for a
  buy, or **less it** for a sell: 2 cents unless an admin set otherwise.
- A resting order fills once the historical price, with the spread, reaches its price.
- Both are flagged.

Past trades come from the **trade archive**, which an admin turns on under **Config → Trade
archive** (see [Market data](/docs/guides/market-data/)). A backtest asks it for a market's trades the first time it needs them, and waits
a little for it to read them from Polymarket.

## What it flags

The summary lists where the backtest could not be wholly true to the past, each with how
often:

| Flag | Means |
| --- | --- |
| lookahead | Something was read as it is now: markets' volume and liquidity, lists picked by them, a dataset replaced whole since. |
| live | A node ran live, as set to, seeing today. |
| skipped | A node was skipped, as set to. |
| assumedFill | An order filled at the historical price and the assumed spread. |
| recordedFill | An order filled against a recorded best bid or ask, not a past trade. |
| noTrades | There were no past trades to fill against: the archive is off, or did not hold the market. |
| queue | A resting order had no recorded depth at its price, and filled only on trades through it. |
| assumedBook | A book, or a quote's best bid and ask, was made of the historical price and the assumed spread. |
| copySizing | Copy sizing took a trader's portfolio value as it is now, for the whole backtest. |
| reconstructed | A trader's positions were rebuilt from their trades up to then. |
| weather | The weather was read with a limit: a forecast from an earlier run, days past what is kept, a station's gap, reports from the archive. |
| dropped | A schedule's time passed over, as a run was still going. |
| note | Anything else to know: tick events worked out from the price, events that started their run late, a trigger that never fires. |

## What it comes to

The summary has the starting cash, the cash at the end, the end equity (cash and what is
held at its last price known), the profit or loss, and how many runs, orders, fills and
payouts there were. It also has the grain of the prices it went by, which is how far they
may lag, and why it stopped early if it did.

## The report

When a backtest ends, Polythought works out its report and keeps it with the backtest. A
cancelled one gets a report of what it came to before it stopped. While it runs, its report
page shows its progress and its equity curve so far, read again every two seconds.

### Equity curve

The equity is the cash and what is held, each holding at its last price known then: the end
equity's rule, at every moment. A holding with no price then counts at nothing.

The backtest values its account after each run, after each fill and payout between runs,
and at each hour while it holds something or has orders resting. Of the values in each
hour of the simulated time, the curve keeps the last, and the highest and lowest where they
are others. So it has at most three points an hour, and its deepest fall is the one over
every value. A period over 100 days has wider steps, 2 hours, 4 and so on, so a curve has
at most 2,400 of them.

Each point also has its equity over the starting cash, **normalized**: 1 where it started,
1.05 for 5% up.

### Profit and loss

- **Total**: the end equity less the starting cash, and as a percent of the starting cash.
- **Realized**: what sales and payouts brought over what the shares sold cost.
- **Unrealized**: what the shares still held at the end were worth then, over what they
  cost.
- **Fees**: every fee paid. They are in the costs and proceeds above, not on top.

Realized and unrealized add up to the total. A share's cost is its average: a sale of part
of a holding takes that part of its cost, as your paper and live books do.

### Drawdown

The **max drawdown** is the deepest fall of the equity from a high, over the curve: in
dollars, and in percent of that high. The report says when the high was, when the low was,
and when the equity got back to the high, or that it never did by the end. On the chart, the
span from the high to its recovery is shaded.

### Trades and win rate

A **trade** is a position in one outcome of a market, from the buy that opened it to the
sale or payout that closed it:

- A buy with nothing held in that outcome opens a trade. More buys add to it.
- A sale takes from it. A sale of part of it, a partial close, keeps the trade open.
- It closes once nothing is held: by the sale of what was left, or by its market's payout,
  $1 or $0 a share.
- A buy after that opens a new trade.

Fills go in the order they happened, so a resting order counts when it filled, not when it
was placed. A trade's **profit or loss** is what its sales and payout brought, fees taken off,
less what its buys cost, fees included.

- A **win** is a closed trade with a gain; a **loss** one with a loss. One that came out even
  is neither.
- The **win rate** is wins over closed trades.
- The **average win** and **average loss** are over those trades.
- Trades still **open at the end** are counted apart, not in the win rate. Their profit or
  loss counts their sales so far, and what they still held at its last price then.

The report keeps up to 10,000 trades.

### By market

The profit and loss by market adds up each market's trades: what was spent, realized,
unrealized, fees, and the total. The largest gain or loss comes first.

### Most held at once

The **most held at once** is the most the backtest had in open positions at one time, at
what they cost, fees included. It is also given as a percent of the starting cash, with when
it was.

### Approximations

The report repeats the grain of the prices and how late they may be, and lists every flag
with how many times it happened. See **What it flags** above.

### Runs

Its runs are counted by how they ended: succeeded, failed, and cancelled, as when a Wait goes
past the end of the period. It also counts the runs in which a node set to **skip** was
skipped, and how many times in all.

The **Runs** list on the report narrows by outcome, one of those, and by when each run
started in simulated time, in UTC. Each opens on the canvas, as an execution does. Through
the API, `GET /api/v1/workflows/{id}/backtests/{bid}/runs` takes `outcome`, `from` and `to`.

### Would have sent

The messages, questions, webhooks, HTTP requests, dataset rows and tasks for your agents its
runs kept instead of sending, counted by node and kind. **List them** shows each, with when it
would have been sent and a link to its run. Personal settings' values, like a webhook's
address, stay hidden from tokens and agents not let see them, as on each run.

## Exports

The report's **Exports** has three downloads, one CSV each:

| Download | A row each |
| --- | --- |
| Trades | trade: when it opened and closed, how, the market and outcome, shares, cost, proceeds, fees, what was held at the end and its worth, and its profit or loss |
| Equity curve | point of the curve: its time, cash, equity, and equity over the starting cash |
| Orders | order, payouts as orders of type SETTLE: its time, node, run, market, side, type, price, shares, what filled, fees and why it ended as it did. Up to 20,000 |

The equity curve downloads at any time, as it stands. Trades and orders come once the
backtest ended.

**Save as a dataset** saves the trades or the equity curve as a new dataset of yours, its
columns those of the CSV, numbers as numbers. A [notebook](/docs/guides/notebooks/) then
reads it by its name. It keeps to your datasets' limits: a dataset too big is refused, and
one that runs out of room on the way is not left half made. Where an admin does not let you
use datasets, there is no saving. A token needs the **data** scope to save one.

## Comparing two

On a report, **Compare with** picks another of your backtests: this workflow's first, then
your other workflows'. Most often it is the same workflow at two versions, or two workflows
over the same period. The comparison shows:

- their key numbers side by side: profit or loss, return, drawdown, win rate, fees, the most
  held at once, runs and the prices' grain;
- both equity curves on one chart, each as a return on its own starting cash, so two of
  different cash compare;
- their flags;
- what they differ in besides what they came to: two workflows or two versions, two periods,
  periods of two lengths, two starting cashes, or prices of two grains.

When their periods differ, the chart draws each curve from its own start, by the time since
it, and says so. Otherwise both share the period's times.

## Agents and notebooks

Agents and notebooks backtest too, through the same backtests: a backtest an agent starts
shows on your **Backtests** page, and one you start in the editor is there for them to read.
Code inside a workflow cannot start one: the SDK for code nodes has no backtest calls.

### Agents over MCP

A backtest is `test_workflow`'s big sibling. An agent tests one item first, then backtests a
period:

| Tool | Scope | What it does |
| --- | --- | --- |
| `backtest_workflow` | Build | Starts a backtest of a saved workflow over a period, with starting cash and the version it read. It returns at once with the backtest's ID, queued. |
| `get_backtest` | Read | Its status and progress, and once it ended, its report: profit and loss, drawdown, win rate, the most held at once, runs, what it would have sent, its first markets, its flags and a page of its trades. `wait` waits up to 50 seconds for it to end. |
| `list_backtests` | Read | Yours, of every workflow or one, the newest first, with status, period and profit or loss. |
| `get_backtest_runs` | Read | Its runs, narrowed by outcome and simulated time. `get_execution` reads one. |
| `compare_backtests` | Read | Two side by side: their key numbers, what they came to said in words, and what else they differ in. |
| `cancel_backtest` | Build | Cancels one that waits or runs. |
| `save_backtest_dataset` | Write datasets and models | Saves an ended one's trades or equity curve as a dataset, which `read_dataset_rows` reads. |

Starting a backtest returns at once, rather than waiting, so a client that gives up on a
long call never starts a second one by calling again. Waiting is `get_backtest`'s, which
only reads. Its answer stays small: a page of trades at a time, the first 10 markets, and
as many flags as fit, the rest counted. Market questions and outcomes come under
`untrusted`, as in every tool. The equity curve and the orders come from the report's
**Exports**, a saved dataset, or the Python SDK.

### Notebooks

The [Python SDK](/docs/guides/notebooks/#backtesting-a-workflow) starts one, waits for
it, and reads its report and tables:

```python
bt = pt.backtests.start("0193…", "2026-06-01", "2026-06-08", cash=500)
bt = pt.backtests.wait(bt, progress=lambda b: print(b["progress"]["percent"], "%"))

report = pt.backtests.report(bt)  # what it came to, and its flags
trades = pt.backtests.trades_frame(bt)  # a row a trade
equity = pt.backtests.equity_frame(bt)  # its equity curve, indexed by time
```

Starting one takes a token with **Build**; reading, **Read**.

## Limits

- One backtest of yours runs at a time; at most 5 wait or run at once. An admin sets how
  many run on the server at once.
- A backtest stops at **10,000 runs**, saying so, its summary as it stood.
- Backtests, their runs, reports and equity curves are deleted **30 days** after they end,
  or as an admin set under **Keep reports for**. A dataset you saved one as is yours, and
  stays.
- An admin can turn backtests off under **Config → Backtests**, where these limits, the fill
  window and the assumed spread are set too.

## Not supported yet

- A market's tick size, least order and fees are as they are now.
- A trader's portfolio value as it was then: Copy sizing takes it as it is now.
- Inbound webhook, Telegram, plugins' and Manual triggers: what starts them cannot be
  replayed.
