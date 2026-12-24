import { NetworkError, SignedOutError, type SignedOutReason } from '@/api/errors'
import { appFetch, send, type FetchLike } from '@/api/http'
import { Session, type Tokens } from '@/api/session'

import type { Account, AccountStore } from './store'

export type ManagerDeps = {
  store: AccountStore
  /** Deletes an account's signing key from the keystore. */
  deleteKey(alias: string): Promise<void>
  /** Forgets the data the app kept of an account, to show offline. */
  dropCache(id: string): Promise<void>
  fetch?: FetchLike
  now?: () => number
}

type Who = { id: string; email: string }

export type AccountsState = {
  loaded: boolean
  /** The phone's storage could not be read: load() tries again. */
  failed: boolean
  accounts: Account[]
  active: Account | undefined
}

/** The server could not be reached to sign the phone out: it stays signed in there. */
export class RevokeFailedError extends Error {
  constructor(cause: unknown) {
    super('Could not reach the server to sign this phone out.', { cause })
    this.name = 'RevokeFailedError'
  }
}

/** A sign-in the phone could not store: it was undone. */
export class NotStoredError extends Error {
  constructor(cause: unknown) {
    super(
      'This phone could not store the sign-in, so it was undone. Free some space, then try again.',
      { cause },
    )
    this.name = 'NotStoredError'
  }
}

/** How long the server gets when what is asked of it must not hold the phone up. */
const shortTimeout = 5000

/** Gives up waiting for work after `ms`, letting it go on by itself. */
async function atMost<T>(ms: number, work: Promise<T>): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined
  work.catch(() => undefined)
  try {
    return await Promise.race([
      work,
      new Promise<never>((_, reject) => {
        timer = setTimeout(() => reject(new NetworkError(new Error('timed out'))), ms)
      }),
    ])
  } finally {
    clearTimeout(timer)
  }
}

/**
 * The phone's accounts, across servers, and the one in use: kept in SecureStore, each
 * with a Session of its own. Screens read it through AccountsProvider.
 */
export class AccountManager {
  private readonly deps: ManagerDeps
  private readonly sessions = new Map<string, Session>()
  private readonly listeners = new Set<() => void>()
  private state: AccountsState = {
    loaded: false,
    failed: false,
    accounts: [],
    active: undefined,
  }
  // Accounts on their way out, their server being told: none of them replaces another.
  private readonly leaving = new Set<string>()
  // Changes one after another, so two never save over each other.
  private queue: Promise<unknown> = Promise.resolve()

  constructor(deps: ManagerDeps) {
    this.deps = deps
  }

  readonly subscribe = (listener: () => void) => {
    this.listeners.add(listener)
    return () => {
      this.listeners.delete(listener)
    }
  }

  readonly getState = (): AccountsState => this.state

  async load(): Promise<void> {
    await this.serial(async () => {
      try {
        const accounts = await this.deps.store.accounts()
        const activeId = await this.deps.store.activeId()
        this.set(accounts, activeId)
      } catch {
        // Not taken for a phone with no accounts, which the next one added would make true.
        this.state = { ...this.state, failed: true }
        for (const l of this.listeners) l()
      }
    })
  }

  /** The account's session, made the first time it is asked for. */
  session(account: Account): Session {
    let s = this.sessions.get(account.id)
    if (!s) {
      s = new Session({
        server: account.server,
        loadTokens: () => this.deps.store.tokens(account.id),
        saveTokens: (t) => this.saveTokens(account.id, t),
        onSignedOut: (reason) => void this.markSignedOut(account.id, reason),
        fetch: this.deps.fetch,
        now: this.deps.now,
      })
      this.sessions.set(account.id, s)
    }

    return s
  }

  /** Stores a session's tokens, but never those of an account the phone forgot meanwhile. */
  private async saveTokens(id: string, tokens: Tokens): Promise<void> {
    await this.serial(async () => {
      if (!this.state.accounts.some((a) => a.id === id && !a.signedOut)) return
      await this.deps.store.saveTokens(id, tokens)
    })
  }

  /**
   * Adds an account just signed in, and uses it. One of the same user on the same server
   * is replaced, signed out there if it was still signed in. One that cannot be stored is
   * undone, on the server too, and NotStoredError says so.
   */
  async add(account: Account, tokens: Tokens): Promise<void> {
    await this.serial(async () => {
      const before = this.state
      const accounts = [...before.accounts.filter((a) => a.id !== account.id), account]
      try {
        await this.deps.store.saveTokens(account.id, tokens)
        await this.deps.store.saveAccounts(accounts)
        await this.deps.store.setActiveId(account.id)
      } catch (e) {
        await this.undo(account, tokens, before)
        throw new NotStoredError(e)
      }
      this.set(accounts, account.id)
    })

    await this.nameOthers(account)
    await this.dropTwins(account)
  }

  private async undo(account: Account, tokens: Tokens, before: AccountsState) {
    const quietly = (work: Promise<unknown>) => work.catch(() => undefined)

    await quietly(
      send(
        this.deps.fetch ?? appFetch,
        deviceURL(account),
        { method: 'DELETE', headers: { Authorization: `Bearer ${tokens.accessToken}` } },
        shortTimeout,
      ),
    )
    await quietly(this.deps.deleteKey(account.keyAlias))
    await quietly(this.deps.store.deleteTokens(account.id))
    await quietly(this.deps.store.saveAccounts(before.accounts))
    await quietly(this.deps.store.setActiveId(before.active?.id ?? null))
  }

  /**
   * Who an account is, as its server says: a sign-in whose first question failed leaves it
   * without a name. If it is the one in use, another of the same user on the same server is
   * signed out, as add does.
   */
  async identify(id: string, user: Who): Promise<void> {
    await this.name(id, user)

    const named = this.state.accounts.find((a) => a.id === id)
    if (named) await this.dropTwins(named)
  }

  private async name(id: string, user: Who) {
    await this.serial(async () => {
      const account = this.state.accounts.find((a) => a.id === id)
      if (!account || (account.userId === user.id && account.email === user.email)) return

      const accounts = this.state.accounts.map((a) =>
        a.id === id ? { ...a, userId: user.id, email: user.email } : a,
      )
      await this.deps.store.saveAccounts(accounts)
      this.set(accounts, this.state.active?.id ?? null)
    })
  }

  /** Asks who the nameless accounts on a new one's server are, to know if it replaces one. */
  private async nameOthers(account: Account) {
    const nameless = this.state.accounts.filter(
      (a) => a.id !== account.id && a.server === account.server && !a.userId && !a.signedOut,
    )

    for (const a of nameless) {
      const ask = async () => {
        const response = await this.session(a).request(`${a.server}/api/v1/me`)
        const user = (await response.json()) as { id?: unknown; email?: unknown }
        if (response.ok && typeof user.id === 'string' && typeof user.email === 'string') {
          await this.name(a.id, { id: user.id, email: user.email })
        }
      }
      // Not known now, it is named the next time it is used.
      await atMost(shortTimeout, ask()).catch(() => undefined)
    }
  }

  /**
   * Signs out the other accounts of the same user on the same server. Only the one in use
   * may do so: two at it at once, as when a page of the old account hears who it is while
   * the new one signs it out, would leave none.
   */
  private async dropTwins(account: Account) {
    if (!account.userId) return
    if (this.state.active?.id !== account.id || this.leaving.has(account.id)) return

    const twins = this.state.accounts.filter(
      (a) => a.id !== account.id && a.server === account.server && a.userId === account.userId,
    )
    for (const a of twins) await this.signOut(a.id, { force: true })
  }

  async switchTo(id: string): Promise<void> {
    await this.serial(async () => {
      if (!this.state.accounts.some((a) => a.id === id)) return

      await this.deps.store.setActiveId(id)
      this.set(this.state.accounts, id)
    })
  }

  /**
   * Signs the phone out of an account: the server ends its tokens, then the phone forgets
   * the account, its key, its tokens and its data. When the server cannot be reached,
   * RevokeFailedError says so. force forgets it anyway, giving the server a few seconds.
   */
  async signOut(id: string, { force = false } = {}): Promise<void> {
    const account = this.state.accounts.find((a) => a.id === id)
    if (!account) return

    this.leaving.add(id)
    try {
      if (!account.signedOut) {
        try {
          const revoked = this.revoke(account)
          await (force ? atMost(shortTimeout, revoked) : revoked)
        } catch (e) {
          if (!force) throw new RevokeFailedError(e)
        }
      }

      await this.forget(id)
    } finally {
      this.leaving.delete(id)
    }
  }

  private async revoke(account: Account): Promise<void> {
    const session = this.session(account)

    try {
      const response = await session.request(deviceURL(account), { method: 'DELETE' })
      // 404: already signed out and gone.
      if (!response.ok && response.status !== 404) {
        throw new NetworkError(new Error(`status ${response.status}`))
      }
    } catch (e) {
      if (e instanceof SignedOutError) return
      throw e
    }
  }

  /** The server stopped taking the account's tokens: what the phone kept of it goes. */
  async markSignedOut(id: string, reason: SignedOutReason): Promise<void> {
    await this.serial(async () => {
      const account = this.state.accounts.find((a) => a.id === id)
      if (!account || account.signedOut) return

      await this.dropSecrets(account)

      const at = new Date((this.deps.now ?? Date.now)()).toISOString()
      const accounts = this.state.accounts.map((a) =>
        a.id === id ? { ...a, signedOut: { reason, at } } : a,
      )
      await this.deps.store.saveAccounts(accounts)
      this.set(accounts, this.state.active?.id ?? null)
    })
  }

  private async forget(id: string): Promise<void> {
    await this.serial(async () => {
      const account = this.state.accounts.find((a) => a.id === id)
      if (!account) return

      await this.dropSecrets(account)

      const accounts = this.state.accounts.filter((a) => a.id !== id)
      const activeId =
        this.state.active?.id === id ? (accounts[0]?.id ?? null) : (this.state.active?.id ?? null)

      await this.deps.store.saveAccounts(accounts)
      await this.deps.store.setActiveId(activeId)
      this.set(accounts, activeId)
    })
  }

  private async dropSecrets(account: Account) {
    this.sessions.get(account.id)?.close()
    this.sessions.delete(account.id)
    await this.deps.store.deleteTokens(account.id)
    await this.deps.deleteKey(account.keyAlias).catch(() => undefined)
    await this.deps.dropCache(account.id).catch(() => undefined)
  }

  private set(accounts: Account[], activeId: string | null) {
    const active = accounts.find((a) => a.id === activeId) ?? accounts[0]
    this.state = { loaded: true, failed: false, accounts, active }
    for (const l of this.listeners) l()
  }

  private serial<T>(work: () => Promise<T>): Promise<T> {
    const run = this.queue.then(work, work)
    this.queue = run.catch(() => undefined)
    return run
  }
}

/** This phone, at the account's server. */
function deviceURL(a: Account): string {
  return `${a.server}/api/v1/me/devices/${encodeURIComponent(a.deviceId)}`
}
