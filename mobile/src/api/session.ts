import { ApiError, NetworkError, SignedOutError, type SignedOutReason } from './errors'
import { appFetch, openStream, requestTimeout, send, type FetchLike, type OpenStream } from './http'
import type { components } from './schema'

type DeviceTokens = components['schemas']['DeviceTokens']

/** An account's tokens on this phone. */
export type Tokens = {
  accessToken: string
  /** Works once: each refresh gives a new one, and one used twice signs the phone out. */
  refreshToken: string
  /** When the access token stops working, in milliseconds since 1970. */
  expiresAt: number
  /**
   * Set before the refresh token is sent, and kept until the server's answer is: with it
   * still there, as after the app was closed in between, nothing tells whether the server
   * took the token, so it is never sent again.
   */
  refreshSent?: true
}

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

export function tokensFrom(t: DeviceTokens, now: number): Tokens {
  return {
    accessToken: t.accessToken,
    refreshToken: t.refreshToken,
    expiresAt: now + t.expiresIn * 1000,
  }
}

/**
 * One account's requests to its server, with its bearer token. The token is refreshed
 * before it ends, and on a 401, once per account at a time: a refresh token works once,
 * and one spent twice signs the phone out, so two requests must never each spend it.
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

  constructor(deps: SessionDeps) {
    this.deps = deps
    this.server = deps.server
    this.fetchImpl = deps.fetch ?? appFetch
    this.now = deps.now ?? Date.now
  }

  /** The access token to send now, refreshed first when it is about to end. */
  async accessToken(): Promise<string> {
    const tokens = await this.current()
    const left = tokens.expiresAt - this.now()

    // With its refresh token sent and no answer, the access token serves until it ends.
    if (left > (tokens.refreshSent ? 0 : refreshAhead)) return tokens.accessToken

    return (await this.refresh()).accessToken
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
    if (this.signedOut) throw new SignedOutError(this.signedOut)

    if (this.unsaved) await this.keep(this.unsaved)

    if (this.tokens === undefined) {
      const loaded = await this.deps.loadTokens()
      // Another request may have loaded them, and refreshed them since.
      this.tokens ??= loaded
    }
    if (this.signedOut) throw new SignedOutError(this.signedOut)

    if (!this.tokens) {
      this.end('ended')
      throw new SignedOutError('ended')
    }

    return this.tokens
  }

  /**
   * Sends the refresh token, at most once ever: a second use would sign the phone out. It
   * is marked as sent, in storage, before it goes. Only an answer from Polythought itself
   * that leaves it unused, such as rate_limited, takes the mark off again.
   */
  private async spendRefreshToken(): Promise<Tokens> {
    const old = await this.current()

    if (old.refreshSent) {
      this.end('interrupted')
      throw new SignedOutError('interrupted')
    }

    // Offline, or with the server down, the token stays unsent.
    await this.reachServer()

    // Not marked, it is not sent either: storage that fails throws here.
    const marked: Tokens = { ...old, refreshSent: true }
    await this.deps.saveTokens(marked)
    this.tokens = marked

    // Out of time, it counts as sent, as with any answer lost.
    const response = await send(this.fetchImpl, `${this.server}/api/v1/devices/refresh`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: JSON.stringify({ refreshToken: old.refreshToken }),
    })
    const body: unknown = await response.json().catch(() => undefined)

    if (!response.ok) {
      const error = new ApiError(response.status, body)
      // A proxy's error page, not the server's word on the token.
      if (error.code.startsWith('http_')) throw error

      if (response.status === 401) {
        const reason: SignedOutReason = /used already/i.test(error.message) ? 'copied' : 'ended'
        this.end(reason)
        throw new SignedOutError(reason)
      }

      await this.keep(old)
      throw error
    }

    if (!isDeviceTokens(body)) throw new NetworkError(new Error('not a refresh answer'))

    const tokens = tokensFrom(body, this.now())
    await this.keep(tokens)

    return tokens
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
  }

  private end(reason: SignedOutReason) {
    if (this.signedOut) return

    this.signedOut = reason
    this.tokens = null
    this.unsaved = null
    this.deps.onSignedOut(reason)
  }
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
