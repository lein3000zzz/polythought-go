---
title: Concepts
description: Workflows, nodes, items, ports and executions.
---

A **workflow** is a small program you draw: **nodes** connected by lines. Each node does one
thing, such as looking up markets, keeping the ones with a tight spread, or posting a
message to a chat. Data flows along the lines from node to node.

## Items

What flows is a list of **items**. An item is one record, such as a market, a trade or a
position, with named fields: `question`, `spread`, `price` and so on. Most nodes take items
in and send items out: Markets sends one item per market, Order books adds each market's
best prices to its item, Filter passes on only the items that match, and
[Split out](/docs/reference/nodes/transform/split-out/) makes an item of each entry of a
list, like a market's outcomes, each with the market's other fields.

A node's settings can use an item's fields. The Webhook node's message, for example, puts
in a field with `{{question}}` or `{{spread}}`, and `{{ dec(spread).times(100) }}` works it out; see
[Expressions](/docs/guides/expressions/).

Every node's page in the [reference](/docs/reference/nodes/) lists the fields of the items
it sends out, or says it passes on the items it receives. Prices, sizes and other decimals
are text, like `"0.0200"`, so they stay exact; times are text too, like
`"2026-10-15T12:00:00Z"`.

## Ports

Nodes take items in and send them out through **ports**. Most have one input and one output,
both called `main`. Some have more: If sends each item out of `true` or `false`, depending
on its [tests](#testing-items). A line connects one node's output port to another's input port, and every
node connected to a port gets the items sent through it.

A few nodes take some of their ports from a setting: a
[Telegram question](/docs/reference/nodes/telegram/ask/) has a port for each of its buttons,
named like the button, besides `timeout`, and a [Switch](/docs/reference/nodes/logic/switch/)
one for each of its rules, besides `other`. Renaming a button or a rule's port in the editor
keeps its lines, and so does moving it; removing one removes them.

## Testing items

[If](/docs/reference/nodes/logic/if/) and [Filter](/docs/reference/nodes/logic/filter/) test
each item: a number compared with a value, like `spread` `lt` `0.02`; text that is a value
(`is`, `isNot`) or contains it, in any case; or a field being there at all, `exists` or
`missing`. **More tests** adds more, a row each, and **Match** says how they count together:

| Match | The item passes when |
|---|---|
| `all` | every test passes (AND) |
| `any` | one or more do (OR) |
| `none` | not one does (NOT) |
| `one` | exactly one does (XOR) |

The first test takes expressions: `{{ bestAsk }}` as its value compares one field with
another. The rows of More tests are plain values. A field a test cannot use, like text
where a number is needed, fails the item, whatever the other tests say: it stops the
execution, or with **Continue on failure** on, leaves on the `error` port.

[Switch](/docs/reference/nodes/logic/switch/) has the same tests, one in each of its
rules, a row each with the port it sends to. Rules are tried in order: the first an item
passes takes it, and items no rule takes leave from `other`. A Switch with `price` `lt`
`0.2` as `longshot` and `price` `gte` `0.8` as `favourite` splits copies by price. Its rules
are plain values too, and one that cannot use an item's field fails the item, as there is
no telling where it goes.

## Merging branches

A port can feed several nodes, splitting the items into branches;
[Merge](/docs/reference/nodes/logic/merge/) brings two back together. It has two inputs, `a`
and `b`, and matches their items on a field: **A's field**, and **B's field** when B names it
otherwise. **Keep** says what goes on:

| Keep | What goes on |
|---|---|
| `both` | A's items with a match in B (AND) |
| `either` | A's and B's, once per key (OR) |
| `onlyA` | A's items without a match in B (NOT) |
| `onlyOne` | the items of A or B with no match in the other (XOR) |
| `join` | A's items with a match, each with B's first matching item under `b` |

An item without the field matches nothing. Both branches start from the same trigger, so
Merge combines the items of one run: copies of a trade only in outcomes a wallet already
holds, say, are the trades on `a` and the wallet's [Positions](/docs/reference/nodes/polymarket/positions/)
on `b`, matched on `tokenId`, keeping `both`.

## Thinning out items

[Sample](/docs/reference/nodes/logic/sample/) takes about a share of the items: at **Chance %**
`30`, about 3 in 10 go on, and the rest leave from `rest`. Each item is decided by a field,
**Decide by**, a trade's `txHash` unless you say: the same item gets the same answer every
time, a re-run or a restart too, and two Sample nodes take different ones.

[Throttle](/docs/reference/nodes/logic/throttle/) lets at most so many items through in a
period, **At most** `3` **In** `24h`, counted per value of **Count per**, like
`trader.address`, or all together when it is empty. A period is any stretch of that length
back from each item, not a calendar day. Items over the limit leave from `limited`. With
**Count** set to `filled`, an item counts only once an order placed for it fills; see
[Count only the copies that filled](/docs/guides/copy-traders/#count-only-the-copies-that-filled).

[Consensus](/docs/reference/nodes/logic/consensus/) lets an item on once enough different
traders agreed: at **At least** `2` **Within** `6h`, a trade goes on when another trader made
the same one in the 6 hours before it. **Agree on** lists what must be the same, the outcome
(`tokenId`) and the `side` by default, and **Who** tells traders apart, `trader.address`; a
trader counts once, however often they trade. From then on in the window, each such item goes
on; the ones before leave from `alone`.

## Memory

A few nodes remember what they saw, across runs and server restarts:
[Only new](/docs/reference/nodes/logic/dedupe/) remembers the items it has let through, each
until **New again after** has gone by, Throttle the items it counts, for its period, and
Consensus who agreed on what, for its window. Memory belongs to the node in its workflow. Runs
started by hand count too; it is kept when the node's settings change; and it goes with the
node when the node, or its workflow, is deleted. A node remembers at most 10,000 items:
past that, the oldest are forgotten first.

The node's settings say how many items it remembers, and **Forget** clears them, so every
item counts as new again.

## Triggers

A workflow starts at a **trigger**, a node with no input:

- [Manual](/docs/reference/nodes/triggers/manual/) starts it when you press **Run**.
- [Schedule](/docs/reference/nodes/triggers/schedule/) starts it at a fixed interval, such as every 15 minutes,
  or at times of day in a time zone; see [Schedules](#schedules).
- [Inbound webhook](/docs/guides/inbound-webhooks/) starts it when another service calls
  its secret address.
- [Market activity](/docs/reference/nodes/triggers/market/) starts it on live trades, order
  book changes or resolutions of the outcomes you choose.
- [Telegram message](/docs/reference/nodes/triggers/telegram/) starts it when you message the
  instance's bot; see [Telegram](/docs/guides/telegram/).

Schedules, market, Telegram and webhook triggers only fire while the workflow is **active**. Switch it on
in the editor; switch it off to stop it. You can always run a workflow by hand, active or not:
Run starts from its Manual trigger, or else from its Schedule, or else from its Inbound
webhook, as if called with nothing.

## Schedules

A Schedule **Runs** `every` so often, or `at` times of day:

- **At** lists the times, 24-hour, one per line: `06:30`, `18:00`.
- **On** ticks the days of the week it runs; none ticked is every day.
- **Time zone** says whose clock: `America/Chicago`, `Europe/London`, `UTC`, as the IANA
  database names them. Daylight saving is followed, so `06:30` in Chicago is 06:30 there
  all year. A time the clocks skip, such as 02:30 the night they go forward, runs at 03:30.

The Wait node's **Until** takes a time zone too.

**Make up a missed run**, off to begin with, covers Polythought being down when a run fell
due. Starting again, the schedule runs once for the latest time it missed, if that was
within **Make up within**, an hour unless you set another. That run's item says
`missed: true`, and `due` is when it was due. A schedule running `every` so often makes up
only when **Run on start** is off, since the start runs it anyway. Switching a workflow on
yourself makes up nothing: only Polythought starting again does.

## Executions

Each start is an **execution**. The trigger's items go to the nodes connected to it, and
the nodes run in order, each once, with every item that reached it. A node no item reached
is skipped.

An execution **succeeds** when every node that ran finished, or **waits** when a node paused
it; see [Waiting](#waiting). It **fails** when a node
fails, for example when the Polymarket API cannot be reached, and then stops. It is
**cancelled** when the workflow is switched off or the server stops while it runs.

Each execution records which nodes ran, how long they took and how many items they took in
and sent out on each port. Runs you start by hand also keep the first few items of every
port, so you can see what flowed through. Finished executions are deleted after a while,
30 days unless an admin
[changed it](/docs/reference/settings/#keep-executions-for).

## Waiting

Some nodes pause the execution instead of finishing at once: [Wait](/docs/reference/nodes/logic/wait/)
holds its items for a while or until a time of day, and
[Telegram question](/docs/reference/nodes/telegram/ask/) waits until you press one of its
buttons. The execution then **waits**: it keeps nothing busy meanwhile, survives a restart
of the server, and carries on from that node when the wait ends, with the nodes after it.

- In the editor, a waiting execution says where it waits and until when, and
  **Cancel execution** ends it.
- Switching a workflow off cancels its executions that wait.
- A wait carries on the workflow as it was when the execution started, even if you edit the
  workflow meanwhile.
- Each user may have a limited number of executions waiting at once, 50 unless an admin
  changed it, and a wait ends within 7 days; see
  [Settings](/docs/reference/settings/#executions).

## When items fail

A node can fail for one item and still work for the others, as when one webhook message is
refused. By default a failed item fails the whole execution. Turn on **Continue on failure**
in the node's settings, and failed items leave on the node's `error` port instead, with the
reason. Connect that port to handle them, say with a Webhook node that tells you, or leave
it unconnected to ignore them.

### Trying again

A node can try again what failed, before it counts as failed: an API that was busy for a
moment, a book that did not load. Its **Retry** setting says how many more times, up to 5,
waiting 1, 2, 4, 8 and 16 seconds between them, at most 2 minutes in all. A node that
failed as a whole runs again; one that failed some items tries those items again, the
others going on as they were, and those that pass on a later try come after them. What no
wait mends is not tried again: a setting that is wrong, a market that is not there, an
answer such as `404`; a `429` or a `503` is.

Nodes that only read, such as Markets, Order books, Copy sizing, Risk guard and an HTTP
request's `GET`, try 3 more times unless you say otherwise. Risk guard tries all its copies
again, not only those that failed, so that each still counts against the caps what the
copies before it took. Nodes that act, such as Webhook, Telegram, AI agent or an HTTP
request's `POST`, try again only when you set Retry, since a retry may do what they do
twice. Place order and Place orders are never retried: an order sent half-way is looked up
and sent once more by itself, where that is safe. A run says how many tries a node took,
such as `Succeeded in 3.2s, after 2 tries`.

Before a node counts a read from Polymarket as failed, the read is itself sent up to 3
more times when it times out, its connection breaks or Polymarket answers `500`. Orders and
cancels are not sent again this way, as they may have gone through.

## Wallets

Some nodes read your own Polymarket account: [Positions](/docs/reference/nodes/polymarket/positions/),
[Open orders](/docs/reference/nodes/polymarket/orders/) and
[Balance](/docs/reference/nodes/polymarket/balance/). They ask for one of your **wallets**,
which you link on the **Wallets** page by its address. Positions are public, so the address
is enough for them. Orders and balance also need the wallet's Polymarket API credentials,
which Polymarket checks before they are stored, encrypted.

To trade, a wallet needs a key. A Deposit Wallet can have a **session key**, once an admin
has entered a Builder key: **Authorise a session key** on its card connects your browser
wallet, such as MetaMask or Rabby, with the account that owns the Deposit Wallet, switches it
to Polygon and asks you to sign once. Polymarket then authorises the key on chain, in a
minute or so, and the card says **Can trade**. Polythought makes the key and keeps it
encrypted; it places and cancels the wallet's orders, nothing else, for 180 days. Your own key
never leaves your browser wallet. Email and Google sign-ins of polymarket.com cannot sign here.

Fourteen days before a session key expires, Polythought says so on Telegram (see
[Notifications](/docs/guides/telegram/#notifications)); **Renew session key** authorises a new
one, and the old one trades until the new one is confirmed. **Remove session key** asks you to
sign once more, to revoke it: Polymarket then cancels its open orders. If you decline, or
choose not to sign, it is removed without revoking: nobody can use it then, and it expires on
its own. While a session key trades for a wallet, its credentials cannot be replaced or
removed by hand; removing the session key removes them.

Any wallet can trade with its private key instead: **Import private key** on its card, where an admin
allows it. It must be the key of the wallet itself, or of the account that owns the wallet's
proxy, Safe or Deposit Wallet, as Polymarket derives them; Polythought checks that before it
keeps the key, and says whose key it is when it does not match. With the key, Polythought
makes the wallet's API credentials itself, replacing any added by hand, and the card says
**Can trade**. The key is kept encrypted and never shown again; **Remove credentials**
deletes it with them, and pasting credentials by hand replaces it.

A private key lets the server sign anything for the wallet, a session key only orders; either
way, keep in the wallet only what you mean to trade. A workflow trades live from one of your
wallets once you switch it to live; see [Trading live](/docs/guides/copy-traders/#trading-live).

To trade, a wallet must also let Polymarket's exchanges move its pUSD and its outcome
tokens: 17 **approvals**, as Polymarket's own client grants them. The card says how many are
missing, as Polymarket's index last saw them, and **Show them** lists them. **Grant
approvals** sets them up for a Deposit Wallet or a Safe: your browser wallet signs once, and
Polymarket's Relayer submits it and pays the gas. With an imported key, Polythought signs
instead, once you confirm. A proxy wallet (email sign-in) is set up only with its imported
key, and an EOA grants its approvals itself, with its own wallet, paying the gas. Granting
needs the admin's Builder key, as session keys do, and Polythought checks the approvals on
chain right before, so nothing is granted twice. Polymarket's index shows new approvals
within a minute or so.

### Email and Google accounts

A polymarket.com account made with email or Google has no browser wallet of its own: its key
lives with Magic, the service it signs in with, and polymarket.com cannot yet authorise a
session key for another app. To trade from here:

1. Signed in to polymarket.com, open [reveal.magic.link/polymarket](https://reveal.magic.link/polymarket),
   sign in to Magic and export the private key.
2. Add it to a browser wallet of your own, such as MetaMask or Rabby (Import account).
3. On the wallet's card here, **Authorise a session key**, and sign with that browser wallet.

The key stays in your browser wallet and never reaches this server; the session key only
places and cancels orders. Polythought checks that the key controls the wallet, and says so
when it does not. Accounts made before 4 May 2026 have a proxy wallet, which has no session
keys yet (Polymarket plans a migration): for those, **Import private key** on the card,
where an admin allows it, is the way, and the server then holds the key.

A workflow only ever reaches its owner's wallets and credentials, and sharing it leaves them
out.

## Limits

To keep a shared instance fair, each user has a limit on workflows, active workflows and
nodes per workflow, and schedules cannot fire faster than a minimum interval. Admins set
them; see [Settings](/docs/reference/settings/#workflows).
