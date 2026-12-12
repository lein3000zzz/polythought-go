---
title: Backtests
description: Replay a workflow over a past period, on a simulated clock, and see what it would have done.
---

A backtest replays one of your workflows over a past period. Its schedules fire as they
would have, its nodes read data as it was then, and its orders fill on paper against what
really traded. Nothing reaches the outside: no order goes to Polymarket, no message is sent,
no row is written. At the end you get a summary of what it came to, and every run it made,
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

At the end, the dialog shows the summary and what the backtest flagged. **Runs** lists every
run it made, at its simulated time: open one to see it on the canvas, as you would an
execution. Its record says what it would have sent and which orders it placed or changed.

## What is simulated

**One clock.** A backtest has a simulated clock, and everything goes by it: every node's
"now", the `Date` your code and expressions see, your schedules, and **Wait**, which moves
the clock on instead of waiting. A backtest of a month takes minutes, not a month.

**Triggers.**

| Trigger | In a backtest |
| --- | --- |
| Schedule | Fires at every time in the period, by its own settings. A time that comes while a run is still going, in a Wait say, is passed over, as a real schedule drops it. |
| Order activity | Fires on what happens to the backtest's own orders: a resting order filling, cancelled or expired, at the simulated time it happens. |
| Market activity, Wallet activity | Not yet: a backtest with them does not start. They come in a later release. |
| Manual | Never fires. A workflow with only a Manual trigger cannot be backtested. |
| Inbound webhook, Telegram, plugins' triggers | Cannot be backtested: what starts them cannot be replayed. |

**Money.** The backtest has a paper account of its own, its starting cash in it. Your
workflow's sizing and caps (Copy sizing, Risk guard) work against that account. Holdings in
a market that resolves during the period pay out $1 or $0 a share at the moment it closed.
At the end, what is still held counts at its last price known then.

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
  backtest's account, for your own wallets. Anyone else's positions are known only as they
  are now, so a backtest refuses to read them.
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
fills, resting orders reached by the price, and the value of what is held.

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
| assumedBook | A book was made of the historical price and the assumed spread. |
| weather | The weather was read with a limit: a forecast from an earlier run, days past what is kept, a station's gap, reports from the archive. |
| copySizing | Copy sizing took a trader's portfolio value as it is now, for the whole backtest. |
| dropped | A schedule's time passed over, as a run was still going. |
| note | Anything else to know. |

## What it comes to

The summary has the starting cash, the cash at the end, the end equity (cash and what is
held at its last price known), the profit or loss, and how many runs, orders, fills and
payouts there were. It also has the grain of the prices it went by, which is how far they
may lag, and why it stopped early if it did.

The equity curve, drawdown, win rate, comparing two backtests, and exports to CSV, a dataset
and the Python SDK come in a later release.

## Limits

- One backtest of yours runs at a time; at most 5 wait or run at once. An admin sets how
  many run on the server at once.
- A backtest stops at **10,000 runs**, saying so, its summary as it stood.
- Backtests and their runs are deleted **30 days** after they end.
- An admin can turn backtests off under **Config → Backtests**, where these limits, the fill
  window and the assumed spread are set too.

## Not supported yet

- Market activity and Wallet activity triggers.
- A market's tick size, least order and fees are as they are now.
- The full report, comparison, exports, and backtests over MCP and the SDKs.
