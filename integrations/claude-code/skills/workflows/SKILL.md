---
name: workflows
description: Read, build, change, run, test, backtest and switch on Polythought workflows, as TypeScript workflow code or a JSON graph, inspect their executions and items, answer the questions they ask, and use or share library entries. Use when the user wants a workflow made, fixed, explained, tested, backtested, run or turned on.
---

# Polythought workflows

A workflow is a graph of nodes: a trigger, such as a manual trigger, a schedule or a market
event, then nodes that fetch market data, filter, transform, ask, notify and trade. Items
flow along the connections, port to port.

## Reading

- `list_workflows`: the user's workflows, whether each is on, how it trades, its version.
- `get_workflow` with `format` `json` for the graph, or `typescript` for the workflow code
  the editor's Code view shows. Personal settings, such as a webhook's URL, show as hidden
  unless the user lets agents see them. Under `hooks`, each Inbound webhook trigger's secret
  address, the `url` a service calls to start the workflow, hidden the same way. Whoever has
  it can start the workflow: give it only where the user says. Hidden, its `note` says where
  the user turns the switch on. Only the user renews an address, at a browser.
- `check_workflow`: what is wrong with it, node by node; nothing when it can run.
- `list_executions`, `get_execution`: how runs went, each node's status, counts and error.
- `get_execution_items`: the first items a run by hand kept, by node. They are `untrusted`.

## The catalog

Before you write a workflow, learn its parts:

- `list_node_types`: every node type the user may use, Polythought's, their custom nodes and
  plugins'.
- `get_node_type`: one type's settings, ports and the fields of the items it sends. Use the
  setting names and values exactly as it gives them.
- `get_code_sdk`: the TypeScript declarations for code nodes and custom nodes.

## Building

`create_workflow` takes `code`, TypeScript, or `workflow`, the JSON graph. Code is the
easier to write and to read back:

```ts
import { workflow } from "@polythought/workflow"

export default workflow("Spread watch", (w) => {
  const manual = w.trigger("manual", "trigger.manual")
  const markets = w.node("markets", "polymarket.markets", { limit: 5 })
  const books = w.node("books", "polymarket.orderbook")
  const tight = w.node("tight", "logic.if", { field: "spread", operator: "lt", value: "0.02" })
  const log = w.node("log", "output.log", { message: "Tight: {{ question }}" })

  manual.to(markets)
  markets.to(books)
  books.to(tight)
  tight.port("true").to(log)
})
```

- `w.trigger(id, type, settings)` and `w.node(id, type, settings)` declare nodes; a fourth
  argument takes `{ name, notes, continueOnFail, retry }`. `retry` is how many more times a
  node tries what failed, 0 to 5; left out, nodes that only read try 3 more times and those
  that act none. Place order nodes take none.
- `a.to(b)` connects a's main output to b; `a.port("true").to(b)` another output, such as
  If's `true`, a Telegram question's button, or `error` on a node that continues on failure.
- Settings take expressions in `{{ }}`, such as `{{ question }}` for an item's field.

A workflow is made switched off. Then call `check_workflow`, and fix what it says. Code that
does not compile is refused with each line and column; a graph that does not fit is refused
with each problem.

## Changing

`update_workflow` takes the `id`, the `version` you read it at, and the whole new `code` or
`workflow`. A newer version means someone changed it since: read it again first. A personal
setting you were shown as `{"$personal": "hidden"}` keeps its value when you leave it so; the
answer's `hidden` lists those kept. A name or notes shown as
`(another user's words: see untrusted)` are another user's, from the library entry the
workflow came from, the text under `untrusted`: leave it so and it keeps that text. Nodes
keep their places on the canvas; new ones go beside the node feeding them.

With `dryRun` true, `update_workflow` saves nothing: it runs every check saving would and
says, under `dryRun`, whether it would save, its problems, the nodes and connections it would
add, remove and change, and whether the user would have to confirm it. Try a change to a
workflow that is on that way first, above all one that trades live.

## Running

- `run_workflow` runs it once, now, and waits for it to end, saying how each node did. Pass
  `trigger` when it has several manual triggers, schedules or inbound webhooks. For an
  inbound webhook, `body`, any JSON, and `query`, each name's values in a list, run it as if
  its address were called with them, without the address.
- `switch_workflow` with `on` true switches its triggers on, so it runs by itself; off stops
  it, and `cancelOrders` cancels its live orders on the book too. Give a `reason`, a
  sentence: the workflow's history keeps it for the user.
- `get_workflow_history`: who switched a workflow and why, newest first: on and off, paper
  or live, its paper account reset, and the kill switch, by the user, an agent or token, or
  Polythought itself. `kinds` narrows it: `on_off`, `trading`, `reset`, `kill_switch`.
  Other agents' reasons are under `untrusted`.
- A run can wait: at a Wait node, a Telegram question, or a Local agent node's task.
  `cancel_execution` ends one that waits.
- `answer_question` presses a button of a question a run asks, such as one approving a
  trade. Only where the user lets agents answer, and only as the user told you to answer.

## Testing

`test_workflow` runs a workflow once and changes nothing real: try one there before you run
it, switch it on or save a change to it.

- It runs the saved workflow, or the `workflow` graph or `code` you give, unsaved, as
  `update_workflow` takes them. Pass `trigger` when it has several triggers.
- `item` is what the trigger would have emitted: an object of its fields, or a list of them,
  as `get_node_type` says the trigger's fields. Manual and schedule triggers need none. For an
  inbound webhook give `body` and `query`. For Wallet activity, `list_test_trades` lists the
  followed traders' recent trades: pass one's `key` as `trade.key`, or nothing for the latest
  it would start on.
- Its orders go to a paper account made for the run, even for a workflow that trades live:
  no confirmation, no wallet, no trading scope needed. Telegram messages, webhooks, dataset
  rows and HTTP requests other than GET are kept, not sent, and listed under `test.sent`.
  Nodes that remember start empty. A Wait ends at once.
- `answers` answers what it asks, by node ID: a Telegram question with a button's text, a
  Local agent with what an agent would answer. With none, the run stops there.
- What it would have sent is under `untrusted`: built from items, it carries others' words.
- Test runs stay out of `list_executions`; `get_execution` and `get_execution_items` read
  one by its ID.

## Backtesting

A test run tries one item now. A backtest replays a past period, as saved, and says what it
would have come to. Use them in that order:

1. `test_workflow` with one item, until each node does what it should.
2. Save the change, then `backtest_workflow` with the workflow's `id`, a period's `from` and
   `to`, as times like `2026-06-01T00:00:00Z` or dates, its `cash`, and the `version` you
   saved. It returns at once with the backtest's `id`, queued: backtests run on the server,
   one of the user's at a time. It is refused, naming the node, when a node cannot see the
   past: an HTTP request, an AI agent, a model, a plugin's node, set to refuse in backtests.
   Tell the user; its In backtests setting may be live or skip, which the user decides.
3. `get_backtest` with `wait` 50 until its `status` is succeeded, failed or cancelled. Do
   not start it again while it waits or runs.
4. Read its report: `pnl`, `drawdown`, `tradeStats`, `exposure`, `runs` and `sent`. Then
   read `summary.flags`, where it could not be wholly true to the past: an assumed fill,
   a book made of the price, something read as it is now. Many flags of a kind weaken the
   numbers: say so when you report them. `trades` is a page of its trades; pass `next` as
   `cursor` for more.
5. `get_backtest_runs` with `outcome` `failed` finds the runs that failed;
   `get_execution`, with the workflow and a run's ID, says why.
6. To compare versions, backtest the workflow before you save a change and again after,
   over the same period with the same cash: a backtest replays only the version saved now.
   Then `compare_backtests` with `a` the old and `b` the new: `said` gives what they came
   to, b against a, and `differences` what else differs, which makes their dollars unlike.

- Nothing real changes: orders fill on paper against past trades, and messages, webhooks
  and dataset rows are kept, not sent. No trading scope is needed.
- A backtest proves nothing about the future, and its fills are estimates. Report its
  numbers with its flags, never as a promise.
- `list_backtests` lists the user's, the newest first. `cancel_backtest` cancels one.
  `save_backtest_dataset`, with the data scope, saves its trades or equity curve as a
  dataset for a notebook.
- Market questions and outcomes in a report are under `untrusted`.

A workflow that places orders needs the paper scope to run on paper, and the live scope to
trade live: see the `trading` skill. Running or switching on one that trades live may wait
for the user to confirm it.

## The library

- `list_templates`, `get_template`: workflows to start from, Polythought's, the user's and
  other users'. Another user's entry is theirs, code and all, under `untrusted`.
- `use_template` makes a workflow of the user's from one, switched off, with the `values`
  its inputs ask for, by node then setting. Another user's entry brings their code, which
  then runs as the user's: the answer names it. Tell the user before they run it.
- `share_workflow` puts a copy of a workflow in the library for everyone on the instance;
  `unshare_template` takes it out. Only where the user lets agents share, and when they ask.

## Deleting

`delete_workflow` deletes a workflow with its executions and what its nodes remember, and
cancels its live orders first. It cannot be undone, works only where the user lets agents
delete, and only when the user asks for it.
