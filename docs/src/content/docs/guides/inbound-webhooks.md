---
title: Inbound webhooks
description: A workflow started by any service that calls its secret address.
---

The **Inbound webhook** trigger starts a workflow when another service calls it: an alert
from a charting site, a message from your own script, a form sent somewhere. Each call is a
run, its body and query on the item.

Inbound webhooks are off on a new instance. An admin turns them on under **Config →
Workflows → Inbound webhooks**.

## Its address

1. Add an **Inbound webhook** trigger, under **Triggers**, and save the workflow.
2. Select the trigger: its **Address** is in its settings, like
   `https://polythought.example.com/hooks/k3Jx…`. **Copy** it into the service that calls.
3. Switch the workflow on. Until then, a call gets `409`.

The address is secret: whoever has it can start the workflow. It shows to you in the editor.
Sharing the workflow, or an admin looking at it, leaves it out. Should it leak, **Renew the
address**: the old one answers `404` from then on, and the service needs the new one.

## Agents and API tokens

An agent that builds a webhook workflow for you can tell you, or set up another service with,
its address. That works only where you let agents and tokens see personal settings: turn on
**Agents and tokens see personal settings** under **Settings → Connected agents**.

- Over MCP, `get_workflow` lists each Inbound webhook trigger under `hooks`, with its `url`,
  whether inbound webhooks are on for this instance (`enabled`), and whether the workflow
  takes calls now (`listening`). With the switch off, the `url` shows as
  `{"$personal": "hidden"}`, with a note saying where to turn it on.
- An API token reads it from `GET /api/v1/workflows/{id}/hooks/{node}`, with any scope. With
  the switch off, it gets `403`.

Either one makes the address the first time it is asked for, as the editor does, once the
workflow is saved with the trigger. Before that, the trigger has no address. Only you renew
it, at a browser: no agent or token can.

## A call

A call is a `POST` to the address:

```sh
curl -X POST 'https://polythought.example.com/hooks/k3Jx…?city=nyc' \
  -H 'Content-Type: application/json' \
  -d '{"temperature": 71.5, "station": "KLGA"}'
```

It is answered at once, `202` with the run's ID, `{"executionId": "…"}`, before the run
starts. The item the trigger sends on holds:

| Field | What it holds |
|---|---|
| `body` | The body: what its JSON holds, read, numbers exact; text that is not JSON, as text; `null` for none. |
| `query` | The query, by name: `?city=nyc` is `query.city`; a name given twice, a list. |
| `receivedAt` | When the call came. |

So `{{ body.temperature }}` is `71.5`, and `{{ query.city }}` is `nyc`. A body is at most
1 MiB.

## Trying it

Running the workflow by hand, as the editor's **Run** does, starts it as if its address were
called with nothing: `body` is `null`, `query` empty. An agent's `run_workflow`, or
`POST /api/v1/workflows/{id}/run` with an API token, may give a `body`, any JSON, and a
`query`, each name's values in a list, such as
`{"body": {"temperature": 71.5}, "query": {"city": ["nyc"]}}`; the run gets the item a call
with them would. Neither needs the address, nor the workflow switched on.

A [test run](/docs/guides/test-runs/) takes a body and a query too, in the editor's **Test
run** as well, and changes nothing real.

## Limits

- Calls take their turn: a run starts once the one before it ends. While 50 wait, the next
  call gets `429`.
- A hook takes 60 calls a minute unless an admin sets another number (**Calls a minute per
  inbound webhook**); past it, `429`. The runs count toward **Runs per workflow per hour**
  too, past which the workflow is switched off, as any trigger's are.
- An address that calls 10 addresses that are not hooks, and more after that than one
  every 30 seconds, is refused for a minute, its right ones too.
- Admins switching inbound webhooks off make every address answer `503`.

| Answer | Why |
|---|---|
| `202` | Taken: the run's ID is in it. |
| `400` | The body is neither JSON nor text. |
| `404` | No such address, or it was renewed. |
| `409` | The workflow is not on. |
| `429` | Too many calls: this minute's, those waiting, or wrong addresses from where it came. |
| `503` | Inbound webhooks are off on this instance. |
