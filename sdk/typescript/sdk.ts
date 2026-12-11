/**
 * The Polythought SDK: what your code imports from "@polythought/sdk".
 *
 * Items are plain JSON. Decimals in them, like prices and sizes, are text such as
 * "0.0200", so they stay exact: do arithmetic on them with {@link dec}. Times are RFC 3339
 * text. Data comes from Polythought through the requests below, which are read-only,
 * reach only your own wallets, and count against the run's limit of data requests.
 *
 * @packageDocumentation
 */

import Big from './big.mjs'

/** A JSON value: what items are made of. */
export type Json = string | number | boolean | null | Json[] | { [field: string]: Json }

/** One record flowing between nodes. */
export type Item = { [field: string]: Json }

// Decimals

/**
 * An exact decimal, for prices, sizes and money, which must not become floats. Make one
 * with {@link dec}. It turns into text in JSON, so you can return it in an item.
 */
export interface Decimal {
  plus(n: DecimalLike): Decimal
  minus(n: DecimalLike): Decimal
  times(n: DecimalLike): Decimal
  /** Keeps 20 decimal places, rounding half up. */
  div(n: DecimalLike): Decimal
  mod(n: DecimalLike): Decimal
  /** To a whole power; negative powers divide, keeping 20 decimal places. */
  pow(exponent: number): Decimal
  abs(): Decimal
  neg(): Decimal
  /** To dp decimal places, 0 unless given; half up unless another mode is given. */
  round(dp?: number, mode?: RoundingMode): Decimal
  /** -1 when less than n, 0 when equal, 1 when greater. */
  cmp(n: DecimalLike): -1 | 0 | 1
  eq(n: DecimalLike): boolean
  gt(n: DecimalLike): boolean
  gte(n: DecimalLike): boolean
  lt(n: DecimalLike): boolean
  lte(n: DecimalLike): boolean
  /** As text with dp decimal places, rounding half up; all of them unless dp is given. */
  toFixed(dp?: number): string
  /** As text, never in exponent form. */
  toString(): string
  /** As a float: for display and Math only, never for prices you act on. */
  toNumber(): number
  /** As text, like toString: what JSON holds. */
  toJSON(): string
}

/** What {@link dec} takes: text like "0.0200", a number, or a decimal. */
export type DecimalLike = Decimal | string | number

/** 0 towards zero, 1 half up, 2 half to even, 3 away from zero. */
export type RoundingMode = 0 | 1 | 2 | 3

// A constructor of our own, so the settings are ours: 20 places for division, half up,
// and never exponent form, which would make "0.00000001" into "1e-8".
const Dec = Big()
Dec.DP = 20
Dec.RM = 1
Dec.NE = -1e6
Dec.PE = 1e6

/**
 * Makes an exact decimal of n. Text that is not a number throws.
 *
 * @example
 * const spread = dec(item.bestAsk).minus(item.bestBid)
 * if (spread.lt("0.02")) return { ...item, spread }
 */
export function dec(n: DecimalLike): Decimal {
  return Dec(n as string) as Decimal
}

// The context

/** The run your code is part of, passed to your function after its own arguments. */
export interface Context<Params extends Record<string, Json> = Record<string, Json>> {
  /** The node's settings, as you configured them. */
  readonly params: Readonly<Params>
  readonly execution: Execution
  /** Writes a line to the run's log, as console.log does. */
  log(...values: unknown[]): void
}

export interface Execution {
  readonly id: string
  readonly workflowId: string
  /** When it started, as RFC 3339 text. */
  readonly startedAt: string
}

// Data requests

/** A market, with the fields of the Markets node's items. Decimals are text. */
export interface Market {
  /** The condition ID, 0x… */
  id: string
  slug: string
  question: string
  /** open, closed, resolved or archived. */
  status: string
  acceptingOrders: boolean
  negRisk: boolean
  tickSize: string
  minOrderSize: string
  volume24h: string
  liquidity: string
  /** When Polymarket listed it, RFC 3339 text. */
  createdAt: string
  /** When it opens, as Polymarket has it, RFC 3339 text. */
  startsAt: string
  /** RFC 3339 text. */
  endsAt: string
  outcomes: Outcome[]
}

export interface Outcome {
  tokenId: string
  label: string
  price: string
}

/** A market search found, with its event. */
export interface FoundMarket extends Market {
  event: string
  eventSlug: string
}

/** One outcome token's order book. Prices and sizes are text. */
export interface OrderBook {
  tokenId: string
  /** Null when that side is empty, as are mid and spread. */
  bestBid: string | null
  bestAsk: string | null
  mid: string | null
  spread: string | null
  /** The sizes on each side, summed over the levels returned. */
  bidDepth: string
  askDepth: string
  /** Best first. */
  bids: Level[]
  asks: Level[]
  /** When Polymarket took it, as RFC 3339 text. */
  at: string
}

export interface Level {
  price: string
  size: string
}

/** An open position in one of your wallets, with the fields of the Positions node's items. */
export interface Position {
  walletId: string
  address: string
  marketId: string
  tokenId: string
  title: string
  outcome: string
  size: string
  avgPrice: string
  currentPrice: string
  value: string
  realizedPnl: string
  unrealizedPnl: string
  redeemable: boolean
}

type Host = (name: string, args: unknown) => unknown

// The runtime's one way out. Only the SDK keeps it: code reaches data through the
// requests below, which Polythought checks.
const g = globalThis as unknown as Record<string, unknown>
const host = g.__host as Host
delete g.__host

async function request<T>(name: string, args: unknown): Promise<T> {
  return host(name, args) as T
}

/** Markets on Polymarket. */
export const markets = {
  /**
   * Finds open markets by words in their event's title, like the Search markets node.
   * At most 50; 10 unless limit says otherwise. closed searches closed markets instead.
   */
  search(
    query: string,
    options: { limit?: number; closed?: boolean } = {},
  ): Promise<FoundMarket[]> {
    return request('markets.search', { query, ...options })
  },

  /** A market by its condition ID (0x…) or its slug; null when there is none. */
  get(idOrSlug: string): Promise<Market | null> {
    return request('markets.get', { id: idOrSlug })
  },
}

/** Order books on Polymarket. */
export const orderBooks = {
  /**
   * The books of up to 50 outcome tokens, in the order asked, null for a token that has
   * none. Up to depth levels on each side: 10 unless given, at most 50.
   */
  get(tokenIds: string[], options: { depth?: number } = {}): Promise<(OrderBook | null)[]> {
    return request('orderBooks.get', { tokenIds, ...options })
  },
}

/** An outcome's price at one moment. */
export interface PricePoint {
  /** RFC 3339 text. */
  at: string
  /** Text, like "0.0200": exact, for {@link dec}. */
  price: string
}

/** How far back a price history goes from now: an hour, 6 hours, a day, a week, 30 days, or all of it. */
export type PriceWindow = '1h' | '6h' | '1d' | '1w' | '1m' | 'max'

/** A time: a Date, RFC 3339 text, or milliseconds since 1970. */
export type TimeLike = Date | string | number

/** Which prices {@link priceHistory.get} gives: a window back from now, or a start and an end. */
export type PriceHistoryOptions =
  | { window?: PriceWindow; start?: never; end?: never }
  | { start: TimeLike; end?: TimeLike; window?: never }

/** Prices over time on Polymarket. */
export const priceHistory = {
  /**
   * An outcome's prices, by its token ID, oldest first: over a window back from now, 1d
   * unless given, or from start until end, now unless given, at most 30 days apart. About
   * 500 points over the time asked, a minute apart at the finest; max gives the whole
   * history at Polymarket's own resolution. A resolved market's last point is where it
   * settled: 1 for the outcome that won, 0 for one that lost.
   *
   * @example
   * const points = await priceHistory.get(tokenId, { window: '6h' })
   * const change = dec(points[points.length - 1].price).minus(points[0].price)
   */
  get(tokenId: string, options: PriceHistoryOptions = {}): Promise<PricePoint[]> {
    const { window, start, end } = options
    return request('priceHistory.get', {
      tokenId,
      window,
      start: start === undefined ? undefined : timeOf('start', start),
      end: end === undefined ? undefined : timeOf('end', end),
    })
  },
}

function timeOf(name: string, at: TimeLike): string {
  const d = new Date(at)
  if (Number.isNaN(d.getTime()))
    throw new Error(`priceHistory.get: ${name}, ${String(at)}, is not a time`)
  return d.toISOString()
}

/** Your positions. */
export const positions = {
  /** The open positions of one of your wallets, by its ID: at most 500; 50 unless limit says otherwise. */
  list(walletId: string, options: { limit?: number } = {}): Promise<Position[]> {
    return request('positions.list', { walletId, ...options })
  },
}

/**
 * What all your workflows hold of one outcome, in the mode the run's workflow trades in,
 * and their buys for it resting on the book or on their way. Amounts are text, for
 * {@link dec}.
 */
export interface Holding {
  /** paper or live: the run's mode. */
  mode: 'paper' | 'live'
  /** The market's condition ID, 0x… */
  marketId: string
  tokenId: string
  shares: string
  /** What the shares cost, fees included: shares times the average price paid. */
  cost: string
  /** The shares the resting buys may still get. */
  restingShares: string
  /** What the resting buys may still spend, at their limits. */
  resting: string
  /** The workflows that hold it or bid for it. */
  workflows: HoldingWorkflow[]
}

/** One workflow's part of a {@link Holding}. */
export interface HoldingWorkflow {
  id: string
  name: string
  /** The workflow is gone, and its live holding outlived it. */
  deleted: boolean
  shares: string
  cost: string
  restingShares: string
  resting: string
}

/**
 * Your cap on one market, in the run's mode: the most all your workflows together may put
 * in it, both outcomes. Amounts are dollars as text, for {@link dec}.
 */
export interface MarketCap {
  mode: 'paper' | 'live'
  marketId: string
  /** The cap; null when you set none. */
  cap: string | null
  /** What your workflows hold in the market, at cost. */
  held: string
  /** What their buys resting on the book or on their way may still spend. */
  resting: string
  /** held and resting together: what counts against the cap. */
  used: string
  /** What a buy may still add: the cap less used, never below 0; null with no cap. */
  left: string | null
}

/**
 * What all your workflows hold, and your cap on one market. Both are in the mode the run's
 * workflow trades in, paper or live. A buy that would take a market over your cap is
 * refused when it is placed, whichever workflow places it.
 */
export const holdings = {
  /**
   * What all your workflows hold, by market and outcome, at cost, with their resting buys;
   * in one market only when market, a condition ID, is given.
   *
   * @example
   * // Skip markets another workflow holds already.
   * const held = new Set((await holdings.list()).map((h) => h.marketId))
   * return items.filter((item) => !held.has(item.marketId))
   */
  list(options: { market?: string } = {}): Promise<Holding[]> {
    return request('holdings.list', { ...options })
  },

  /**
   * Your cap on a market, by its condition ID, and what is left under it, so you can size a
   * buy within it.
   *
   * @example
   * const room = await holdings.cap(item.marketId)
   * const spend = room.left === null ? dec('10') : dec(room.left).lt('10') ? dec(room.left) : dec('10')
   */
  cap(marketId: string): Promise<MarketCap> {
    return request('holdings.cap', { market: marketId })
  },
}

/** A moment by a time zone's clock. */
export interface ZoneTime {
  /** The zone, as the IANA database names it, like America/Chicago. */
  zone: string
  /** The local date, like 2026-11-24. */
  date: string
  /** The local time, like 06:30:00. */
  time: string
  /** The local day of the week: mon, tue, wed, thu, fri, sat or sun. */
  weekday: string
  /** Its offset from UTC, like -06:00. */
  offset: string
  /** The same, in minutes: -360. */
  offsetMinutes: number
  /** What the zone calls itself then, like CST or CDT. */
  abbreviation: string
  /** Whether daylight saving time is on. */
  dst: boolean
  /** The moment as RFC 3339 text with the zone's offset, like 2026-11-24T06:30:00-06:00. */
  iso: string
}

interface ZonePeriods {
  name: string
  periods: {
    from: number | null
    until: number | null
    offset: number
    abbreviation: string
    dst: boolean
  }[]
}

// Each zone asked once a run: Polythought answers with its offsets a year either side.
const zoneCache = new Map<string, ZonePeriods>()
const weekdays = ['sun', 'mon', 'tue', 'wed', 'thu', 'fri', 'sat']

/**
 * The time now, or at at, by a time zone's clock, as the IANA database names the zone
 * (America/Chicago, Europe/London, UTC), daylight saving followed: zone("America/Chicago").time
 * is the time in Chicago. at is a Date, RFC 3339 text or milliseconds, within a year of now.
 */
export function zone(name: string, at?: Date | string | number): ZoneTime {
  let z = zoneCache.get(name)
  if (!z) {
    z = host('zone', { name }) as ZonePeriods
    zoneCache.set(name, z)
  }

  const ms = at === undefined ? Date.now() : new Date(at).getTime()
  if (Number.isNaN(ms)) throw new Error(`zone: ${String(at)} is not a time`)

  const p = z.periods.find(
    (p) => (p.from === null || p.from <= ms) && (p.until === null || ms < p.until),
  )
  if (!p) throw new Error('zone: give a time within a year of now')

  const local = new Date(ms + p.offset * 1000)
  const pad = (n: number, width = 2) => String(n).padStart(width, '0')
  const date = `${pad(local.getUTCFullYear(), 4)}-${pad(local.getUTCMonth() + 1)}-${pad(local.getUTCDate())}`
  const time = `${pad(local.getUTCHours())}:${pad(local.getUTCMinutes())}:${pad(local.getUTCSeconds())}`
  const minutes = Math.abs(p.offset) / 60
  const offset = `${p.offset < 0 ? '-' : '+'}${pad(Math.floor(minutes / 60))}:${pad(minutes % 60)}`

  return {
    zone: z.name,
    date,
    time,
    weekday: weekdays[local.getUTCDay()],
    offset,
    offsetMinutes: p.offset / 60,
    abbreviation: p.abbreviation,
    dst: p.dst,
    iso: `${date}T${time}${offset}`,
  }
}

// Running code

declare const console: { log(...values: unknown[]): void }

interface Invocation {
  exports: string
  export: string
  args: Json[]
  each?: boolean
  context: { params: Record<string, Json>; execution: Execution }
}

// invoke is what the runner calls: one of the code's exports, with its arguments and then
// the context. With each, it is called once for each element of the first argument,
// keeping each call's value or what it threw, so one element failing fails only itself.
async function invoke(call: Invocation): Promise<unknown> {
  const fn = (g[call.exports] as Record<string, unknown> | undefined)?.[call.export]
  if (typeof fn !== 'function') {
    throw new Error(`the code exports no function named ${call.export}`)
  }

  const ctx: Context = Object.freeze({
    params: Object.freeze(call.context.params),
    execution: Object.freeze(call.context.execution),
    log: (...values: unknown[]) => console.log(...values),
  })

  if (!call.each) return fn(...call.args, ctx)

  const [elements, ...rest] = call.args as [Json[], ...Json[]]
  const out: { value?: unknown; error?: string }[] = []

  for (const element of elements) {
    try {
      out.push({ value: (await fn(element, ...rest, ctx)) ?? null })
    } catch (e) {
      out.push({ error: String(e) })
    }
  }

  return out
}

Object.defineProperty(globalThis, '__polythought_invoke', { value: invoke })
