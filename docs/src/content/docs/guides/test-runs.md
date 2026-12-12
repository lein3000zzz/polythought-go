---
title: Test runs
description: Run a workflow with an item you give, and see what it would do, changing nothing real.
---

A test run runs a workflow once, from one of its triggers, with an item you give: a trader's
past trade, a webhook's body, a market event. It goes through every node as a real run
would, but nothing real changes. You see what each node did, the orders it placed on a paper
account of its own, and everything it would have sent.

Any workflow you own can be tested: on or off, on paper or live. In the editor, the test
runs your draft as it is on the canvas, unsaved changes included. Nothing is saved.

To replay a workflow over a past period instead, see [Backtests](/docs/guides/backtests/).

## In the editor

Press **Test run** at the top of the editor.

1. Pick the trigger to start from.
2. Give what it would have emitted:
   - **Manual** and **Schedule** need nothing.
   - **Inbound webhook** takes a body, as JSON, and a query, a `name=value` a line.
   - **Wallet activity** lists the recent trades of the traders it follows, read from
     Polymarket as the trigger would have seen them. Pick one, or leave it to replay the
     latest the trigger would have started on. A trade it would have skipped, such as a sell
     when it follows buys only, can still be picked: the run says so.
   - Other triggers take the item as JSON. The box starts with each of the trigger's fields
     filled in, to change.
3. Answer the questions it asks, if you like: a Telegram question with one of its buttons,
   a Local agent with what your agents would answer.
4. Press **Run test**.

The canvas shows how each node went, as for any run, with **Test run** in the bar above it.
With no node selected, the panel on the right shows the paper orders and what the run would
have sent. Select a node to see its items and what that node would have sent.

Test runs are listed apart from executions: open **History** and its **Test runs** page.

## What runs, and what is kept

| Node | In a test run |
| --- | --- |
| Place order, Place orders, plugins' orders | Placed on a paper account made for this run, with the paper starting cash, filled against the live order book as paper orders are. A workflow that trades live is tested on paper too: no confirmation is asked, no wallet is touched. |
| Copy sizing, Risk guard, Cancel orders | See the run's own paper account only: its cash, holdings, spending and resting orders. Never the workflow's real books. |
| Your cap on one market | Does not apply to a test run: its buys are not checked against it, and they never count toward it, as its account is in no real books. Code that reads what your workflows hold, or the room under the cap, sees the run's own account alone, with no cap. |
| Telegram message, Telegram question | Kept, not sent. |
| Webhook | Kept, not sent, with its body and the names of its headers. |
| HTTP request | GET, HEAD and OPTIONS are sent, as they only read. Other methods are kept, not sent, and the node goes on as if answered `204 No Content`. |
| Record | The rows are kept, not written. Rows the dataset would refuse are refused as they would be. |
| Only new, Throttle, Consensus, plugins' stores | Remember for this run only, starting empty. The workflow's own memory is not read or changed. With **Count** set to `filled`, the run's own orders that fill count in the run's memory. |
| Wait | Ends at once. The run notes when it would have gone on. |
| Telegram question, plugins' questions | Take the answer you gave, and go on through that button. With no answer, the run stops there, cancelled, saying so. |
| Local agent | Takes the answer you gave. The task it would have handed your agents is kept. With no answer, the run stops there. |
| Market data, Order books, Read dataset, weather, Ask a model, AI agent, code | Run as normal. What an AI agent or a model spends is real, and counts toward your caps, but a test run sends no notice of them. Your model's last answer or error stays as it was. |
| Plugins' fetches | As HTTP request: only what reads is sent. Of one not sent, the run keeps the method and the host, and the names of its headers: not its path or body, which may carry the plugin's secrets. |

A plugin's node runs its own process. What it asks of Polythought stays in the test run, and
the plugin is told it is a test run. What its process does on its own, such as the files it
keeps, is the plugin's to hold back.

A GET is sent because it should only read. Some services change things on a GET all the
same: a link that sends a message, say. Test such a request with another method, or leave it
out of the test.

## What it never changes

Where a test run would have sent to one of your personal settings, such as a webhook's
address, agents and tokens you have not let see those get it hidden, wherever it turns up in
the run.

A test run moves nothing a real run keeps: the workflow's orders, holdings and paper
account, its run stats and results, its executions list, what its nodes remember, the runs an
hour its triggers may start, and the actions waiting for you to confirm. Nobody is told of
it: no failure notice, no update on the dashboard. Its paper account is thrown away when it
ends; an order left resting never fills.

## Agents and the API

Agents test with `test_workflow`. It takes the workflow's ID, and may take a graph or code to
test instead, as `update_workflow` takes one, so an agent can try a change before it saves
it. `list_test_trades` lists the trades a Wallet activity trigger could replay. The result
has the run, as `run_workflow` gives it, with the paper orders and what it would have sent,
the latter marked as others' words.

Over the API: `POST /api/v1/workflows/{id}/test-runs` runs one, `GET` lists them, and
`POST /api/v1/workflows/{id}/test-runs/trades` lists the trades to replay. Testing needs the
build scope; listing trades, read. A test run never needs the paper or live scope: it trades
nothing real.

## Limits

- Test runs are kept for 3 days, then deleted. An admin can change it: **Keep test runs
  for**.
- Each user, with their agents and tokens, may start 60 test runs an hour. Past it, a test
  run is refused until the hour moves on. An admin can change it: **Test runs per user per
  hour**.
