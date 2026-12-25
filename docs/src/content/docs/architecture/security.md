---
title: The security model
description: Who can sign in and how, what guards the browser's requests, how secrets are kept, what the server reaches out to, and how users' code and plugins are held apart.
---

Polythought holds things worth stealing: keys that sign orders, API keys, other people's
workflows. Its defences are in layers, each meant to hold if the one before it fails.

```mermaid
flowchart TB
  browser[Browser] -- "same origin, HttpOnly cookie, CSP" --> caddy[Caddy]
  caddy -- "/api" --> api[API: origin check, body limit, rate limits]
  api --> services[Services: every action checks its owner or admin]
  services --> db[(Postgres: secrets sealed, tokens hashed)]
  services --> out[Outbound: the guard refuses the internal network]
  services --> code[User code: WebAssembly, runner processes, sandbox]
  services --> plugins[Plugins: permissions, signatures, sandbox]
```

## Accounts

Registration is by invite unless an admin opens or closes it. An invite's code is found by its
hash; using it and creating the account happen in one transaction, so an invite admits no more
sign-ups than it allows. A request to join reaches the admins only after its address was
confirmed by a mailed link.

Passwords are at least 12 characters, hashed with Argon2id and compared in constant time; a
sign-in with an unknown address checks a dummy hash, so it takes as long as a wrong password,
and whether an account is disabled or unverified is said only after the password is right.
Forms that could reveal which addresses have accounts, password reset, a new verification
link, a request to join, answer at once and the same way, and do their work after.

A session is a random 256-bit token, kept only as its hash, in an HttpOnly, SameSite=Lax
cookie, Secure and named `__Host-` over https, so a sibling subdomain cannot set it. Sessions
end after 7 idle days or 30 in all. API tokens are the same kind of secret, sent as a Bearer
header, with the scopes chosen as they were made, as agents' grants have them; a token made
before scopes has them all. A token does only what its scopes allow, on `/api/v1` and over
MCP alike: read; build, workflows, nodes and credentials; settings, the account's own;
paper; live; admin, for an admin. Every scope brings read. Paper and live are told apart
inside a route: setting a workflow live, or saving, switching on or running one that trades
live, needs live, as does turning the kill switch off; any token may turn it on. Every route
of the API that changes something names its scope, and one that names none takes no token.
Neither a token nor an agent ever does what needs a person at a browser: changing the
password, making or revoking tokens, storing wallet credentials, importing a private key,
approving session keys or a wallet's approvals, or allowing an agent.

Agents such as Claude Code sign in with OAuth 2.1, through the user's browser. The agent
registers, or names a metadata document at an https address it controls; the user sees on a
consent page which it is, the host its document is published at or its own word, and ticks
what it may do, live trading and admin unticked to start with. Only a browser session can
allow it. An agent allowed before goes through without asking only where it comes back to
its own site over https; one coming back to the user's machine, where any program could be
listening, takes a click. A request wrong after the client and redirect check out goes back
to the agent with the error at once only where the user allowed it before; otherwise the
page shows the error and where it would go, with a link. Redirects that start a program of
the system's, such as `ms-msdt:` and `search-ms:`, are refused. The code it
gets back works once, for ten minutes, and only with the PKCE verifier the agent started
with. Its access token lasts an hour; its refresh token works once, for 30 days, and each
refresh gives a new pair. A code or refresh token used twice means a copy is about, so the
grant is revoked, with every token it gave. Tokens are kept only as hashes, and Settings lists
each agent allowed, to revoke.

At `/mcp`, every request's token is checked as it comes: an agent's with its grant and its
user, so revoking the agent or disabling its user stops it at once, and allowing it less
narrows the tokens it has. Revoking an agent or a token also closes its sessions and refuses
the live actions it asked for that still wait; a call that waited for the user's answer in
the agent's window checks the agent again before it carries anything out, as it is then.
A confirmed action is carried out only as the user saw it: a call that would now do
otherwise, or reach another action that waits, is refused. An admin can switch agents off for the whole instance. What an
agent or an API token reads of a workflow, over MCP or the API, leaves its personal settings
out, such as a webhook's URL, which can be a secret, unless its owner lets them see those, at
a browser; a workflow they save keeps those as they were. An Inbound webhook trigger's secret
address goes by the same switch, and only the user renews one, at a browser. Nor do they delete workflows,
custom nodes or credentials, or share workflows to the library, unless the user lets them, at
a browser, each switch on its own. A credential's secret never comes back to them, but a
workflow they build could send it wherever its nodes call: they save, switch on or run a
workflow that uses one, test one, list a key's models, or change where one goes, only where
the user lets them use credentials, a switch of its own, off to start with. Nor do they answer the questions the
user's workflows ask, often how the user approves a trade, unless the user lets them, and the
question then says who answered. What reaches real money, going live, switching on, running
or changing a workflow that trades live or a custom node it uses, and turning the kill switch
off, waits for the user to confirm it at a browser or on Telegram, where they have it wait,
as they do to start with; neither an agent nor a token can loosen those switches, or confirm
its own there. With **Also ask in the agent's window** on, off to start with, an agent's
client that shows no links asks with a form whose answer counts, and that answer comes from
the agent's own client: one that is compromised, or a program holding the agent's access
token, could confirm for the user. An API token is asked by a link to Polythought only, the
user deciding there. An admin's agent's or
token's work on another user's role, account, caps or code access waits the same way, and so
does its changing Config, restarting the server, approving a plugin and changing plugins. It
never sees a user's email, never sets a secret setting, nor the mail server settings, which
say where the mail password and every reset link go, and creates no account with a
password unless an admin lets it; it invites instead. An agent takes the tasks of the
user's Local agent nodes only with the tasks scope, unticked to start with, and every word
of a task comes marked as the workflow's, not the user's.
Text others wrote comes marked as such, a workflow's name and its nodes' names and notes
too where another user wrote them, in the library entry it was made from, until the user
changes them.

Every admin action checks the role in the service, not only in the page, and the last admin
cannot be demoted or disabled. Disabling a user signs them out everywhere, stops their
workflows and turns their kill switch on, cancelling their resting live orders; they are
refused on their next request, by session, token, agent, phone or Telegram.

### Phones

A phone signs in with the companion app as a device, in one of two ways: with the account's
email and password, under the same rules and limits as the browser's sign-in, or with a code
that **Settings, Devices** shows at a browser, as a QR code or to type. The code works once,
for ten minutes, and is kept only as its hash. A device gets tokens of its own, never a
cookie: an access token (`pd_…`) that lasts an hour, and a refresh token that works once.
Each refresh gives a new pair; a refresh token used twice means a copy is about, so the
device is signed out. One exception is for a phone that loses its connection before the
answer comes: within a minute it may send the token again, as long as nobody used the pair it
gave. The new pair replaces that one, and a replaced token shown later signs the device out
too, so two holders never both stay signed in. A device stays signed in while it is used at least once in 30 days, and
a user has at most 10; an admin sets both under **Config, Accounts**. Every new phone is told
to its owner, on Telegram and by mail. Settings lists the phones, and revoking one ends its
tokens and its event streams at once. Changing or resetting the password signs every phone
out, and ends a pairing code not used yet. A phone's token works on `/api/v1` only, never at
`/mcp`.

A phone turns its alerts on itself, in the app. It registers where it takes them with
`PUT /api/v1/me/devices/{id}/push`, with its own token, and only for itself: never at a browser,
with an API token, or for another phone. It gives an FCM token or a UnifiedPush endpoint, with
the key and auth secret that each alert is encrypted to. An endpoint must be https, at most
2048 characters, with no user or password in it. Where it points is checked again as each
alert is sent, as for webhooks. The server keeps one target for each phone, the auth secret
sealed, and a new registration replaces the last. The server has one key pair for alerts, made
when the first phone asks for it: the phone subscribes to its push service with the public half,
and every alert to an endpoint is signed with the private half (VAPID, RFC 8292). So a push
service that checks the signature, as Google's does, takes alerts for that phone from this
server alone, even if the endpoint leaks. **Settings, Devices** shows whether each
phone takes alerts, and how, but never its token or endpoint. From there the user can send any
phone a test alert, and a phone can send one to itself: three at once, then one a minute.
Revoking a phone drops its target with its tokens, so no alert goes to it after. The
[push relay](/docs/self-hosting/push-relay/) page says what carries the alerts.

A phone reads what its user reads, with two exceptions: it never sees the admin's pages, and
it sees personal settings, such as webhook addresses, only where the user lets agents and
tokens see them. It does what lowers risk: switching a workflow off, turning the kill switch
on, refusing a held action, cancelling a resting order, a run or a backtest. Of
what raises risk it does four things only: approving a held action, turning the kill switch
off, and switching on or running a workflow. Each needs the request signed by a key the phone
made in its hardware keystore, which unlocks only after a fingerprint or the screen lock. The
app makes a key for each account it signs in to. The phone asks for a nonce, which works once
for a minute, and signs the server's address, the request's method, path and query, the hash
of its body, and the nonce, so a signature fits one request to one server only. A
request without one is refused, never held. Everything else stays at a browser: wallets and
keys, API tokens, market caps, settings, Telegram, and the admin's pages.

## The browser

Caddy serves the app, the docs and the API on one origin, so there is no CORS to get wrong.
A request that changes something with the session cookie must come from that origin, by its
`Origin` or `Referer`; one with a Bearer token needs no such check, as browsers never add
the header themselves. Nor do the endpoints agents' programs call to sign in, which take no
cookie.

The app's Content-Security-Policy lets scripts come only from its own origin, frames from
none, and connections only to its own API. The docs' policy is the same, plus their few
inline scripts by hash, written when they build. The API's answers carry accounts' data, so
they say `Cache-Control: no-store`, and no browser's or app's HTTP cache keeps them on disk.
The exceptions are the event stream and the Python SDK's files, which say `no-cache`. Request bodies are capped at 1 MiB, except
plugin archives, which stream.

Rate limits are per address and per action: signing in (per address, and per address and
account, with a looser limit per account from everywhere so a stranger cannot lock its owner
out), signing up, resetting a password, verifying, invites, requests to join. Behind a proxy,
only the proxies an admin names may say what a client's address is.

## Secrets

Secrets are sealed with envelope encryption before they reach the database, each bound to its
row and field, under master keys from the server's environment; there is no fallback to plain
text. They never come back out of the API. [Data and storage](/docs/architecture/data/#sealed)
lists what is sealed and how keys rotate. Importing a private key is off on an instance with
open registration, and a key must control the wallet it is imported for.

## Reaching out

What a workflow or plugin asks the server to fetch goes through one guard, on every
connection and redirect, after DNS: addresses inside the server's network are refused,
private, loopback, link-local and the less common ranges that reach them, so a webhook cannot
be turned on the server's own services, and a name that resolves inside cannot either.
Webhooks, OpenAI-compatible model addresses, plugins' fetches, plugin archives fetched by
URL and agents' metadata documents all go through it, the last from public addresses unless
an admin allows otherwise with a setting of their own; an admin may let workflows reach private addresses, for a self-hosted
service beside the server. A webhook's extra headers go only to the host named; a redirect
elsewhere loses them.

The server itself calls Polymarket, Polygon's RPC, Telegram, the mail server, the model
providers a user's key names, and GitHub for the repository's stars, which an admin can turn
off.

## Code and plugins

User code runs in a WebAssembly engine with no files, network or environment, held to memory,
time and output, its data requests read-only and its owner's; on a public instance, in runner
processes kept to one owner each, in the Linux sandbox. See
[User code and WebAssembly](/docs/architecture/user-code/).

Plugins run in the same sandbox, get only the permissions an admin approved by name, and are
held to the files that were approved; a signed plugin's later versions must be signed by the
same key. See [Plugins](/docs/architecture/plugins/). Neither ever sees the server's
environment, so neither has its database's address or its keys.

## What is recorded

The Config page keeps a history of every change, who made it and when, secrets only as
changed; plugins keep an audit of every install, approval and change, with its source,
signer and digest. The log records sign-ins and their failures, tokens made, accounts changed
and by whom, and requests refused for their origin, with route templates, never paths that
might carry an ID or a token.
