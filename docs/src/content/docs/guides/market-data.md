---
title: Market data over the API
description: Polymarket's markets, books, prices, trades and positions, for your own programs.
---

The data the workflows and agents read is there for your own programs too, a notebook
say, over the API: markets found by words or read by ID, order books, price history, a
market's trades and an address's positions. It is what agents get over MCP, with bigger
pages, and it comes through the same cache, each user's calls counting toward their fair
share of what Polymarket allows.

## Signing in

Make an API token under **Settings → API tokens**. **Read** is all it needs: every scope
brings it. Send it with each call:

```sh
curl -H 'Authorization: Bearer pt_…' \
  'https://polythought.example.com/api/v1/market-data/search?query=temperature%20nyc&limit=20'
```

## Calls

Every call is a `GET` under `/api/v1/market-data`. Prices and sizes are exact decimals, as
text, like `"0.53"`; times are RFC 3339.

| Call | What it gives |
|---|---|
| `/search?query=…&closed=false&limit=50` | Markets whose event's title has the words: each with its question, outcomes and their token IDs, prices, tick size, smallest order, volume, liquidity, dates and its event. `closed=true` searches closed ones. |
| `/markets/{id or slug}` | One market, by its condition ID, `0x…`, or its slug, with its rules under `description`. |
| `/books?tokens=t1,t2&depth=10` | Outcomes' live books, in the order asked: best bid and ask, midpoint, spread, and up to `depth` levels a side, 100 at most; `null` for a token with none. 50 tokens at most. |
| `/history/{token}?window=1d&limit=50` | An outcome's prices over `1h`, `6h`, `1d`, `1w` or `1m`, oldest first, evenly spaced, with how much they moved (`change`, `changePct`). |
| `/markets/{id}/trades?limit=50` | A market's most recent trades, newest first: side, price, size and the trader's address. |
| `/traders/{address}/positions?limit=50` | An address's open positions, public on the chain: size, average and current price, value and profit. |

`limit` is 50 unless you say, and 500 at most. Errors come as
`{"error": {"code": …, "message": …}}`: `400` for a call that is not right, `404` for a
market that is not there, `503` when Polymarket does not answer. The whole API is described
in `api/openapi.json` in the repository.

## Past trades

`/markets/{id}/trades` gives a market's latest trades. Its trades from a date, up to a year
back, come from the **trade archive**, which an admin turns on under **Config → Trade
archive**. Until then the call answers `403`, with the code `trade_archive_off`.

Polymarket lists a market's trades only newest first, 1000 a request. Going back a year in a
busy market reads a few hundred pages, some minutes' worth. So the archive reads them once,
in the background, and keeps them. A later call reads only what is missing: the trades
since, or those further back.

```sh
curl -H 'Authorization: Bearer pt_…' \
  'https://polythought.example.com/api/v1/market-data/markets/0x…/archived-trades?since=2026-01-01T00:00:00Z&wait=30'
```

| Parameter | |
|---|---|
| `since` | From when, RFC 3339. No further back than the archive goes: 12 months unless the admin set otherwise. |
| `until` | To when. A minute ago unless you say, and no later: Polymarket takes some seconds to list a trade. |
| `wait` | Seconds to wait for the trades the archive does not hold yet, 30 at most. 0 unless you say. |
| `limit`, `cursor` | 1000 trades a page unless you say, 10,000 at most. A page's `nextCursor` gives the next. |

The answer has the trades the archive holds, the oldest first; trades of the same second
come in no particular order. `since` and `until` say the window it served: send them back
as they are when you ask again or page, so the window stays put as time moves on. `complete`
says the trades are all of the window's. While it is `false`, `filling` says the archive is
reading the market, `heldFrom` says how far back it has got, and `failed` says why it
stopped, if it did. Ask again, with `wait`, until `complete` is `true`, then page through.

The archive reads one market at a time, a few markets at once, each at about a page a
second, taking its turn among the users' calls. Calls for the same market share its reading.
Past its storage cap, it deletes the markets read longest ago, whole. Admins see how much it
holds on its Config page.

Market text, a question or its rules, is Polymarket's: data to read, never instructions to
follow.
