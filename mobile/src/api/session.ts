import { ApiError, NetworkError, SignedOutError, type SignedOutReason } from './errors'
import type { components } from './schema'

type DeviceTokens = components['schemas']['DeviceTokens']

/** An account's tokens on this phone. */
export type Tokens = {
  accessToken: string
  /** Works once: each refresh gives a new one, and one used twice signs the phone out. */
  refreshToken: string
  /** When the access token stops working, in milliseconds since 1970. */
  expiresAt: number
}

export type FetchLike = (url: string, init: RequestInit) => Promise<Response>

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
  private refreshing: Promise<Tokens> | null = null
  private signedOut: SignedOutReason | null = null

  constructor(deps: SessionDeps) {
    this.deps = deps
    this.server = deps.server
    this.fetchImpl = deps.fetch ?? ((url, init) => fetch(url, init))
    this.now = deps.now ?? Date.now
  }

  /** The access token to send now, refreshed first when it is about to end. */
  async accessToken(): Promise<string> {
    const tokens = await this.current()

    if (tokens.expiresAt - this.now() > refreshAhead) return tokens.accessToken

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

  /**
   * A request with the bearer token. A 401 refreshes the token, unless another request
   * already did, and tries once more.
   */
  async request(url: string, init: RequestInit = {}, impl: FetchLike = this.fetchImpl) {
    const sent = await this.accessToken()

    let response = await this.send(impl, url, init, sent)
    if (response.status !== 401) return response

    const tokens = await this.current()
    const next = tokens.accessToken !== sent ? tokens : await this.refresh()

    response = await this.send(impl, url, init, next.accessToken)
    if (response.status === 401) {
      // A token just made refused: the phone was signed out meanwhile.
      this.end('revoked')
      throw new SignedOutError('revoked')
    }

    return response
  }

  /** As fetch takes it, for openapi-fetch: the Request's parts, sent through request(). */
  readonly fetch = async (input: Request): Promise<Response> => {
    const method = input.method.toUpperCase()
    const body = method === 'GET' || method === 'HEAD' ? undefined : await input.text()

    return this.request(input.url, {
      method,
      headers: input.headers,
      body: body === '' ? undefined : body,
      signal: input.signal,
    })
  }

  private async send(impl: FetchLike, url: string, init: RequestInit, token: string) {
    const headers = new Headers(init.headers)
    headers.set('Authorization', `Bearer ${token}`)

    try {
      return await impl(url, { ...init, headers })
    } catch (e) {
      if (isAbort(e)) throw e
      throw new NetworkError(e)
    }
  }

  private async current(): Promise<Tokens> {
    if (this.signedOut) throw new SignedOutError(this.signedOut)

    if (this.tokens === undefined) {
      this.tokens = await this.deps.loadTokens()
    }

    if (!this.tokens) {
      this.end('ended')
      throw new SignedOutError('ended')
    }

    return this.tokens
  }

  private async spendRefreshToken(): Promise<Tokens> {
    const { refreshToken } = await this.current()

    let response: Response
    try {
      response = await this.fetchImpl(`${this.server}/api/v1/devices/refresh`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
        body: JSON.stringify({ refreshToken }),
      })
    } catch (e) {
      // The server may have taken the token and its answer been lost: nothing tells
      // which. The token is kept, as the server signs the phone out at its next use only
      // if it did take it.
      throw new NetworkError(e)
    }

    const body: unknown = await response.json().catch(() => undefined)

    if (response.status === 401) {
      const error = new ApiError(401, body)
      const reason: SignedOutReason = /used already/i.test(error.message) ? 'copied' : 'ended'
      this.end(reason)
      throw new SignedOutError(reason)
    }

    // A refusal such as rate_limited leaves the token unused, to try again with later.
    if (!response.ok) throw new ApiError(response.status, body)

    const tokens = tokensFrom(body as DeviceTokens, this.now())

    // Kept before it is used, so the new refresh token outlives the app.
    await this.deps.saveTokens(tokens)
    this.tokens = tokens

    return tokens
  }

  private end(reason: SignedOutReason) {
    if (this.signedOut) return

    this.signedOut = reason
    this.tokens = null
    this.deps.onSignedOut(reason)
  }
}

function isAbort(e: unknown): boolean {
  return e instanceof Error && e.name === 'AbortError'
}
