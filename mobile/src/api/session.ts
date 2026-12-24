import { ApiError, NetworkError, SignedOutError, type SignedOutReason } from './errors'
import { appFetch, openStream, requestTimeout, send, type FetchLike, type OpenStream } from './http'
import type { components } from './schema'

import { backoff, sleep } from '@/lib/sleep'
import { boot, elapsed } from '@modules/clock'

type DeviceTokens = components['schemas']['DeviceTokens']

/** An account's tokens on this phone. */
export type Tokens = {
  accessToken: string
  /** Works once: each refresh gives a new one. See Session for when it may be sent again. */
  refreshToken: string
  /** When the access token stops working, in milliseconds since 1970. */
  expiresAt: number
  /**
   * When the refresh token was first sent: set before it goes, and kept until the server's
   * answer is, also when the app is closed in between. While it is there, the server may
   * have taken the token. `true` where the time could not be told.
   */
  refreshSent?: Sent | true
}

/** A time by the phone's running time (@modules/clock), and which start of the phone it is from. */
export type Sent = { at: number; boot: number }

export type SessionDeps = {
  /** The account's server: https://polythought.example.com. */
  server: string
  loadTokens(): Promise<Tokens | null>
  saveTokens(tokens: Tokens): Promise<void>
  /** The server refused the refresh token: the account is signed out on this phone. */
  onSignedOut(reason: SignedOutReason): void
  fetch?: FetchLike
  now?: () => number
}

/** How long before it ends an access token is refreshed. */
export const refreshAhead = 60_000

/** How long the server gets to say it is there, before a refresh token is sent to it. */
const reachTimeout = 15_000

/**
 * How long after it was first sent a refresh token may be sent again, when no answer came.
 * The server takes it again for a minute after its first use (repeatFor in
 * internal/core/services/auth/devices.go).
 */
export const repeatFor = 45_000

/** How long each sending may take: the last one, sent at 45 seconds, ends within that minute. */
const refreshTimeout = 15_000

export function tokensFrom(t: DeviceTokens, now: number): Tokens {
  return {
    accessToken: t.accessToken,
    refreshToken: t.refreshToken,
    expiresAt: now + t.expiresIn * 1000,
  }
}

/**
 * One account's requests to its server, with its bearer token. The token is refreshed
 * before it ends, and on a 401, one refresh per account at a time.
 *
 * A refresh token works once, and one used twice signs the phone out, as a copy may be
 * about. There is one exception: with no answer, the phone may send it again within a
 * minute, as long as nothing the lost answer gave was used. The new answer replaces that
 * one. So only this class sends a refresh token, one sending after another, and it stores
 * the tokens of an answer before it uses them.
 */
export class Session {
  readonly server: string

  private readonly deps: SessionDeps
  private readonly fetchImpl: FetchLike
  private readonly now: () => number
  private tokens: Tokens | null | undefined
  // New tokens the phone could not store yet: not used until it has.
  private unsaved: Tokens | null = null
  private refreshing: Promise<Tokens> | null = null
  private signedOut: SignedOutReason | null = null
  // Ends the refresh under way as the account is signed out or forgotten.
  private readonly over = new AbortController()

  constructor(deps: SessionDeps) {
    this.deps = deps
    this.server = deps.server
    this.fetchImpl = deps.fetch ?? appFetch
    this.now = deps.now ?? Date.now
  }

  /**
   * The access token to send now. About to end, it still serves while it is refreshed,
   * which may take a minute of trying; ended, the new one is waited for.
   */
  async accessToken(): Promise<string> {
    const tokens = await this.current()
    const left = tokens.expiresAt - this.now()

    if (left <= 0) return (await this.refresh()).accessToken

    if (tokens.refreshSent ? mayRepeat(tokens.refreshSent) : left <= refreshAhead) {
      // What went wrong shows once the token is needed, or the session ended by itself.
      this.refresh().catch(() => undefined)
    }
    return tokens.accessToken
  }

  /**
   * New tokens for the refresh token, one refresh at a time: a caller that asks while
   * one is under way gets its result.
   */
  refresh(): Promise<Tokens> {
    if (!this.refreshing) {
      this.refreshing = this.spendRefreshToken().finally(() => {
        this.refreshing = null
      })
    }

    return this.refreshing
  }

  /** A request with the bearer token, its answer read whole. */
  request(url: string, init: RequestInit = {}, timeout = requestTimeout): Promise<Response> {
    return this.withToken(
      (token) => send(this.fetchImpl, url, withBearer(init, token), timeout),
      (response) => response.status,
    )
  }

  /** Opens an answer that goes on, such as the event stream, with the bearer token. */
  stream(url: string, init: RequestInit = {}): Promise<OpenStream> {
    return this.withToken(
      async (token) => {
        const opened = await openStream(this.fetchImpl, url, withBearer(init, token))
        if (opened.response.status === 401) opened.close()
        return opened
      },
      (opened) => opened.response.status,
    )
  }

  /**
   * Sends with the bearer token. A 401 refreshes the token, unless another request already
   * did, and tries once more.
   */
  private async withToken<T>(attempt: (token: string) => Promise<T>, status: (t: T) => number) {
    const sent = await this.accessToken()

    let result = await attempt(sent)
    if (status(result) !== 401) return result

    const tokens = await this.current()
    const next = tokens.accessToken !== sent ? tokens : await this.refresh()

    result = await attempt(next.accessToken)
    if (status(result) === 401) {
      // A token just made refused: the phone was signed out meanwhile.
      this.end('revoked')
      throw new SignedOutError('revoked')
    }

    return result
  }

  /**
   * As fetch takes it, for openapi-fetch: the Request's parts, sent through request(), its
   * answer waited for no longer than `timeout`.
   */
  readonly fetchWithin =
    (timeout: number) =>
    async (input: Request): Promise<Response> => {
      const method = input.method.toUpperCase()
      const body = method === 'GET' || method === 'HEAD' ? undefined : await input.text()

      return this.request(
        input.url,
        {
          method,
          headers: input.headers,
          body: body === '' ? undefined : body,
          signal: input.signal,
        },
        timeout,
      )
    }

  readonly fetch = this.fetchWithin(requestTimeout)

  private async current(): Promise<Tokens> {
    this.checkOpen()

    if (this.unsaved) await this.keep(this.unsaved)

    if (this.tokens === undefined) {
      const loaded = await this.deps.loadTokens()
      // Another request may have loaded them, and refreshed them since.
      this.tokens ??= loaded
    }
    this.checkOpen()

    if (!this.tokens) {
      this.end('ended')
      throw new SignedOutError('ended')
    }

    return this.tokens
  }

  /**
   * Gets new tokens for the refresh token. It is marked as sent, with the time, in storage,
   * before it first goes. With no answer it goes again, for repeatFor at most; after that,
   * or when the time cannot be told, never. The server's own answers are final.
   */
  private async spendRefreshToken(): Promise<Tokens> {
    const old = await this.current()
    // Sent before, by this session or before the app was closed, with no answer.
    let lost = old.refreshSent !== undefined

    if (old.refreshSent) {
      if (!mayRepeat(old.refreshSent)) {
        this.end('interrupted')
        throw new SignedOutError('interrupted')
      }
    } else {
      // Offline, or with the server down, the token stays unsent.
      await this.reachServer()
      await this.markSent(old)
    }

    for (let tries = 1; ; tries++) {
      try {
        const tokens = await this.sendRefreshToken(old, lost)
        // Failing to store them loses nothing: they are stored later, and not asked for again.
        await this.keep(tokens)
        return tokens
      } catch (e) {
        this.checkOpen()
        if (!(e instanceof LostAnswer)) throw e

        lost = true
        const wait = backoff(tries)
        const sent = this.tokens?.refreshSent
        if (!sent || !mayRepeat(sent, wait)) throw e.cause

        await sleep(wait, this.over.signal)
        this.checkOpen()
        // The phone may have slept meanwhile, or the app been frozen.
        if (!mayRepeat(sent)) throw e.cause
      }
    }
  }

  /** Not marked, it is not sent either: storage that fails throws here. */
  private async markSent(old: Tokens) {
    const start = boot()
    const marked: Tokens = {
      ...old,
      refreshSent: start === null ? true : { at: elapsed(), boot: start },
    }
    await this.deps.saveTokens(marked)
    this.checkOpen()
    this.tokens = marked
  }

  /**
   * Sends it once and gives the tokens of the answer. Anything but the server's own answer
   * is a LostAnswer. By then the request is ended, and what it may still bring is ignored:
   * the server replaces those tokens as it answers the next one.
   */
  private async sendRefreshToken(old: Tokens, lost: boolean): Promise<Tokens> {
    let response: Response
    try {
      response = await send(
        this.fetchImpl,
        `${this.server}/api/v1/devices/refresh`,
        {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
          body: JSON.stringify({ refreshToken: old.refreshToken }),
          signal: this.over.signal,
        },
        refreshTimeout,
      )
    } catch (e) {
      throw new LostAnswer(e)
    }
    this.checkOpen()

    const body: unknown = await response.json().catch(() => undefined)

    if (response.ok) {
      // Such as the page of a Wi-Fi network to sign in to.
      if (!isDeviceTokens(body)) throw new LostAnswer(new NetworkError(new Error('not tokens')))
      return tokensFrom(body, this.now())
    }

    const error = new ApiError(response.status, body)
    // A proxy's error page, not the server's word on the token.
    if (error.code.startsWith('http_')) throw new LostAnswer(error)

    if (response.status === 401) {
      const reason: SignedOutReason = /used already/i.test(error.message) ? 'copied' : 'ended'
      this.end(reason)
      throw new SignedOutError(reason)
    }

    // An answer such as rate_limited leaves the token as it was: unused, unless an earlier
    // sending got no answer.
    if (!lost) await this.keep({ ...old, refreshSent: undefined })
    throw error
  }

  private checkOpen() {
    if (this.signedOut) throw new SignedOutError(this.signedOut)
  }

  /** Stores tokens, then uses them: what the app uses always outlives it. */
  private async keep(tokens: Tokens) {
    this.unsaved = tokens
    await this.deps.saveTokens(tokens)
    if (this.unsaved === tokens) {
      this.unsaved = null
      if (!this.signedOut) this.tokens = tokens
    }
  }

  private async reachServer() {
    const response = await send(
      this.fetchImpl,
      `${this.server}/api/v1/version`,
      { headers: { Accept: 'application/json' } },
      reachTimeout,
    )
    if (!response.ok) throw new ApiError(response.status, undefined)
  }

  /** Ends the session as the phone forgets the account: nothing more is sent with it. */
  close() {
    this.signedOut ??= 'ended'
    this.tokens = null
    this.unsaved = null
    this.over.abort()
  }

  private end(reason: SignedOutReason) {
    if (this.signedOut) return

    this.signedOut = reason
    this.tokens = null
    this.unsaved = null
    this.over.abort()
    this.deps.onSignedOut(reason)
  }
}

/** No answer to a refresh that says what became of the token. */
class LostAnswer extends Error {
  constructor(cause: unknown) {
    super('no answer to the refresh', { cause })
  }
}

/**
 * Whether a refresh token first sent then may be sent again, `wait` milliseconds from now.
 * Not when the phone restarted in between, as its running time began anew.
 */
function mayRepeat(sent: Sent | true, wait = 0): boolean {
  if (sent === true || sent.boot !== boot()) return false

  const since = elapsed() - sent.at
  return since >= 0 && since + wait <= repeatFor
}

function withBearer(init: RequestInit, token: string): RequestInit {
  const headers = new Headers(init.headers)
  headers.set('Authorization', `Bearer ${token}`)
  return { ...init, headers }
}

export function isDeviceTokens(v: unknown): v is DeviceTokens {
  if (typeof v !== 'object' || v === null) return false

  const t = v as Record<string, unknown>
  return (
    typeof t.accessToken === 'string' &&
    t.accessToken !== '' &&
    typeof t.refreshToken === 'string' &&
    t.refreshToken !== '' &&
    typeof t.expiresIn === 'number'
  )
}
