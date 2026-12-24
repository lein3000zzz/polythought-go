import { NetworkError, SignedOutError, type SignedOutReason } from '@/api/errors'
import { Session, type FetchLike, type Tokens } from '@/api/session'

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
   * is replaced, signed out there if it was still signed in.
   */
  async add(account: Account, tokens: Tokens): Promise<void> {
    const old = this.state.accounts.find(
      (a) =>
        a.id !== account.id &&
        a.server === account.server &&
        a.userId !== undefined &&
        a.userId === account.userId,
    )

    await this.serial(async () => {
      await this.deps.store.saveTokens(account.id, tokens)

      const accounts = [...this.state.accounts.filter((a) => a.id !== account.id), account]
      await this.deps.store.saveAccounts(accounts)
      await this.deps.store.setActiveId(account.id)
      this.set(accounts, account.id)
    })

    if (old) await this.signOut(old.id, { force: true })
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
   * RevokeFailedError says so, and force forgets it anyway.
   */
  async signOut(id: string, { force = false } = {}): Promise<void> {
    const account = this.state.accounts.find((a) => a.id === id)
    if (!account) return

    if (!account.signedOut) {
      try {
        await this.revoke(account)
      } catch (e) {
        if (!force) throw new RevokeFailedError(e)
      }
    }

    await this.forget(id)
  }

  private async revoke(account: Account): Promise<void> {
    const session = this.session(account)

    try {
      const response = await session.request(
        `${account.server}/api/v1/me/devices/${encodeURIComponent(account.deviceId)}`,
        { method: 'DELETE' },
      )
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
