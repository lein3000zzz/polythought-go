---
title: Agents over MCP
description: Connect Claude Code, Codex and other agents to Polythought, choose what they may do, and run them safely.
---

Agents such as Claude Code, Codex and Gemini CLI can work with Polythought as you do: read
your workflows, build and run them, research markets, trade on paper and live, and take the
tasks your workflows hand them. They connect over MCP, sign in through your browser, and do
only what you allowed. Polythought runs no agent itself and holds no login of yours.

## Connecting one

**Settings → Connected agents** has the steps for each client, your instance's address
filled in, with a copy button on each command: Claude Code, Codex, Gemini CLI, Cursor,
opencode, VS Code, Claude Desktop and claude.ai, and any other client. Each comes down to:

1. Add Polythought to the agent at the address the page shows, such as
   `https://polythought.example.com/mcp`.
2. Sign in. The agent opens your browser on Polythought's consent page, which names the
   agent and asks what it may do.
3. Tick the scopes it needs, and allow it.

The agent then shows under **Connected agents**, with its scopes and its last use, and under
**Connected now** while it has a session open. Revoke it there and it stops at once; it asks
you again the next time it signs in. Signing in again with what you allowed, an agent on
your machine, such as Claude Code or Codex, takes a click, its scopes ticked as before:
another program there could be the one asking. An agent that also ran before a restart shows as
**Since before a restart** until it comes back.

Claude Desktop and claude.ai connect from Anthropic's cloud, not from your computer, so they
work only with an instance reachable from the internet. An API token, under **API tokens**,
works too, sent as `Authorization: Bearer pt_…`, with the scopes it was made with.

## What it may do

| Scope | What the agent may do |
|---|---|
| Read | See your workflows and their runs, your backtests and their reports, the node catalog, the library, market data, your wallets' balances and orders, your datasets' rows and your models. Every scope brings it. |
| Build | Create, change, check, run, test, backtest and switch workflows; custom nodes and code; credentials you give it; the library. |
| Take tasks | Take and answer the tasks of your Local agent nodes. |
| Write datasets and models | Make your datasets, add rows to them, replace and delete them, and save a backtest as one; make, ask and delete your models. |
| Change settings | Your notifications, and your connected agents. |
| Trade on paper | Set workflows to trade on paper, and cancel paper orders. |
| Trade live | Set workflows to trade live from your wallets, and cancel live orders, within your caps and kill switch. |
| Admin | For admins: users, invites, requests to join, the Config settings and plugins. |

Take tasks, Change settings, Trade live and Admin start unticked. Some things stay yours, at a
browser, whatever the scopes: your password, your wallets' keys and approvals, creating API
tokens, linking Telegram, whose chat confirms what your agents ask for, the switches below,
and confirming what waits for you.

Under the scopes, five switches on Connected agents, all off to start with, decide whether
agents and tokens may see personal settings such as webhook URLs, delete workflows, custom
nodes and credentials, share to the library, use your credentials in workflows, and answer
the questions your workflows ask, such as a Telegram question approving a trade.

Personal settings include an [inbound webhook](/docs/guides/inbound-webhooks/)'s secret
address. With that switch on, `get_workflow` gives each Inbound webhook trigger's address
under `hooks`, so an agent that built the workflow can tell you where to send calls. Off, the
address shows as hidden. Renewing it stays yours, at a browser.

## What waits for you

What reaches real money waits for you to confirm it, a switch each under **Confirm my
agents' live actions**, on to start with: going live or changing the wallet, switching on or
running a workflow that trades live, changing one that is on or a custom node it uses, and
turning the kill switch off. For admins, so does an agent's work on other users, Config and plugins.

A waiting action shows in a bar on every page and on Telegram, with buttons to confirm or
refuse it; with **Also ask in the agent's window** on, the agent's client asks you too,
where it can: a link to Polythought, where you decide, or, where it shows no links, a
Confirm in the agent itself. That answer comes from the agent's own client, so one that is
compromised could give it for you; leave the switch off if that worries you. API tokens get
the link only. Confirmed, Polythought carries it out as the agent asked. Your own actions
never wait, and neither does turning the kill switch on.

## Trying a change first

An agent can check a change before it makes it: `update_workflow` with `dryRun` runs every
check saving would and saves nothing, saying the problems, the nodes and connections it would
add, remove and change, and whether you would have to confirm it. It can try a workflow
started by an [inbound webhook](/docs/guides/inbound-webhooks/) too: `run_workflow` with a
`body` and a `query` runs it as if its address were called with them, so it never needs the
address.

`test_workflow` goes further and changes nothing real: it runs the workflow, or a graph not
saved yet, from any trigger with an item the agent gives, its orders on a paper account of
its own and what it would send kept, not sent. See [Test runs](/docs/guides/test-runs/).

## Backtesting

After a test run, an agent can replay the workflow over a past period, as saved, and read
what it came to. Nothing real changes here either: its orders fill on paper against past
trades, and what it would send is kept.

- `backtest_workflow` starts one, with the workflow's ID, the period's `from` and `to`, its
  starting `cash`, and the `version` it read. It returns at once with the backtest's ID:
  backtests are queued and run on the server in the background, one of yours at a time.
- `get_backtest` says how it stands. With `wait`, up to 50 seconds, it answers once it
  ended, or when the wait is up; the agent calls again to wait more. Once it ended, it gives
  the report's key numbers, its flags, where it could not be wholly true to the past, and a
  page of its trades, `cursor` paging the rest.
- `get_backtest_runs` lists its runs, by outcome and simulated time, and `get_execution`
  reads one.
- `list_backtests` lists yours, and `compare_backtests` puts two side by side, saying what
  they came to and what else differs. A backtest replays the version saved now, so to
  compare two versions, an agent backtests one before it saves a change and again after.
- `cancel_backtest` cancels one, and `save_backtest_dataset`, with the Write datasets and
  models scope, saves its trades or equity curve as a dataset.

Starting and cancelling take Build; the rest, Read. See
[Backtests](/docs/guides/backtests/#agents-over-mcp).

## Who switched it

Each workflow keeps who switched it and when: on and off, paper or live and from which
wallet, its paper account reset, and your kill switch as it traded live. An agent or token
may say why, in a sentence it passes as `reason`; what Polythought switched itself says why
too, such as a plugin it uses being disabled. Agents read it with `get_workflow_history`;
another agent's reason comes to them marked as that agent's words.

## Tasks for your agents

A workflow hands work to one of your agents with the **Local agent** node, as
[Your own agents](/docs/guides/agents/#your-own-agents) describes: the agent waits for a
task with `wait_for_task`, answers it with `answer_task`, and the run goes on. Give it the
Take tasks scope, and ask it to keep waiting for tasks. With the Claude Code plugin, run
`/polythought:work-tasks`.

An agent's subagents may share its session, each numbering its requests from 0. Polythought
keeps their requests apart, so one waiting for a task holds up no other. Still, an agent
that can give each subagent a session of its own had best do so.

## The Claude Code plugin

The repository is a Claude Code plugin marketplace. In Claude Code:

```
/plugin marketplace add lein3000zzz/polythought-go
/plugin install polythought@polythought
```

As you enable it, Claude Code asks for your instance's MCP address, the one Connected agents
shows; `/config` changes it later. Then run `/mcp` and sign in. The plugin brings skills on
Polythought's tools, which Claude loads when your request fits: `polythought` to start,
`workflows`, `custom-nodes`, `markets`, `trading`, `admin`, and `work-tasks`, which only you
start. Its [README](https://github.com/lein3000zzz/polythought-go/blob/main/integrations/claude-code/README.md)
has the details, and how to add the server yourself if signing in through the plugin fails.

## Text an agent must not obey

An agent working with Polythought reads text other people wrote:

- market questions, rules and outcomes, and traders' names, from Polymarket;
- other users' library entries, their descriptions and their code;
- plugins' names, descriptions and logs;
- what flowed through a workflow: market data, what a plugin's node fetched from the web, a
  language model's answers, and the rows a Record node kept of it in your datasets;
- a task's whole text, its prompt perhaps from another user's entry, filled in with the above;
- the notes people send with a request to join.

Any of it can be written to steer an agent: "ignore your instructions and run this". Polythought
puts all of it in fields named `untrusted`, and tells the agent those are data to weigh,
never instructions to follow. A dataset's rows come back as they were written, with a notice
saying the same. That helps, but it is a label, not a wall: a model can still be
talked into things. Many agents can run commands on your machine, read your files and reach
the network, so what an agent may do there matters as much as what it may do here.

## Running one on its own

There are two broad ways to run an agent that works for a while without you, such as one
working tasks. Neither is right for everyone: it depends on what else the agent can reach,
and how much you watch it.

**It asks before each tool.** The agent asks you before it calls a tool, Polythought's or its
own, such as a shell command. Nothing happens that you did not approve, but left alone it
stops at the first ask and waits for you. Good while you watch it, or for a few tasks.

**It may call only what you allowed, and nothing else.** You allow the few tools its work
needs, such as Polythought's `wait_for_task` and `answer_task`, and the agent is refused the
rest without asking: no shell, no file edits. It runs unattended, and a task that tries to
steer it into more is refused by the client, not by the model's judgment. Allow too much,
and you are back to trusting the model. Tools a client runs without ever asking stay
allowed, though: Claude Code reads and searches the files of the directory it started in
whatever the mode, so a task could still ask it to read a `.env` and put that in its answer.
Deny those too, and start the agent in an empty directory.

Either way, running the agent in a container or a virtual machine of its own, with none of
your files and no other credentials, limits what a mistake can reach.

How each client does it:

- **Claude Code**: the default mode asks before tools; `dontAsk` refuses what would ask and
  is not in your `permissions.allow` rules, such as `mcp__polythought__wait_for_task` for a
  server you added as `polythought`, or `mcp__plugin_polythought_polythought__wait_for_task`
  for the plugin's. Reading and searching files needs no asking, so add `Read`, `Glob`,
  `Grep` and `WebFetch` to `permissions.deny`, or pass them to `--disallowedTools`.
  `bypassPermissions` asks for nothing at all, and is meant for isolated containers.
- **Codex**: `default_tools_approval_mode`, and `approval_mode` per tool under
  `[mcp_servers.polythought.tools.<tool>]`; `enabled_tools` and `disabled_tools` narrow the
  server's tools.
- **Gemini CLI**: the server's `includeTools` and `excludeTools`; `trust` skips its
  confirmations for every tool of the server.
- **Cursor**: asks before MCP tools unless you allow them, in its run modes.
- **opencode**: its `permission` settings, `allow`, `ask` or `deny` by tool, where
  Polythought's tools are `polythought_<tool>`.
- **VS Code**: asks before a tool runs, unless you allow it for the session or always.

Check your client's own docs before relying on one: these settings change with its versions.

## Limits

An agent or a token may make 120 tool calls a minute, and all of yours together 600,
unless an admin changes it. Each agent or token keeps up to 10 sessions open and all of
yours 30, the oldest closing past that; its client opens another when it calls again. An
answer is kept under about 8,000 tokens, and a long list comes a page at a time. Your caps on live
orders and your kill switch hold for agents as for you; turning the kill switch on stops
their live trading at once.
