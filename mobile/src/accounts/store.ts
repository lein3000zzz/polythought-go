import * as SecureStore from 'expo-secure-store'

import type { SignedOutReason } from '@/api/errors'
import type { Sent, Tokens } from '@/api/session'

/** An account on this phone: a user on a server, signed in as one of its devices. */
export type Account = {
  /** This phone's own name for it, never sent anywhere. */
  id: string
  /** The server's origin: https://polythought.example.com. */
  server: string
  /** Its host, as shown: polythought.example.com. */
  host: string
  /** Plain http, to this phone or a private address. */
  insecure: boolean
  /** Who it is, as the server said once signed in. */
  email?: string
  userId?: string
  /** This phone as the server knows it. */
  deviceId: string
  deviceName: string
  /** The alias of its signing key in the Android Keystore. */
  keyAlias: string
  addedAt: string
  /** Set once the server stopped taking its tokens: signed out on this phone. */
  signedOut?: { reason: SignedOutReason; at: string }
}

/** An account's name as people read it: who, at which server. */
export function accountLabel(a: Account): string {
  return a.email ? `${a.email} at ${a.host}` : a.host
}

// SecureStore keeps each value encrypted with a key of its own in the Android Keystore.
// Keys may hold letters, digits, dots, dashes and underscores only.
const accountsKey = 'accounts.v1'
const activeKey = 'accounts.active'
const tokensKey = (id: string) => `account.${id}.tokens`
const lockAfterKey = 'lock.after'
const dismissedUpdateKey = 'update.dismissed'

async function readJSON<T>(key: string, valid: (v: unknown) => v is T): Promise<T | null> {
  const text = await SecureStore.getItemAsync(key)
  if (text === null) return null

  try {
    const v: unknown = JSON.parse(text)
    return valid(v) ? v : null
  } catch {
    return null
  }
}

function isAccount(v: unknown): v is Account {
  if (typeof v !== 'object' || v === null) return false

  const a = v as Record<string, unknown>
  return (
    typeof a.id === 'string' &&
    typeof a.server === 'string' &&
    typeof a.host === 'string' &&
    typeof a.insecure === 'boolean' &&
    typeof a.deviceId === 'string' &&
    typeof a.deviceName === 'string' &&
    typeof a.keyAlias === 'string' &&
    typeof a.addedAt === 'string'
  )
}

function isAccountList(v: unknown): v is Account[] {
  return Array.isArray(v) && v.every(isAccount)
}

function isSent(v: unknown): v is Sent {
  return (
    typeof v === 'object' &&
    v !== null &&
    'at' in v &&
    typeof v.at === 'number' &&
    'boot' in v &&
    typeof v.boot === 'number'
  )
}

function isTokens(v: unknown): v is Tokens {
  if (typeof v !== 'object' || v === null) return false

  const t = v as Record<string, unknown>
  return (
    typeof t.accessToken === 'string' &&
    typeof t.refreshToken === 'string' &&
    typeof t.expiresAt === 'number' &&
    (t.refreshSent === undefined || t.refreshSent === true || isSent(t.refreshSent))
  )
}

/** Where the phone keeps its accounts and their tokens: SecureStore, never plain storage. */
export const accountStore = {
  async accounts(): Promise<Account[]> {
    return (await readJSON(accountsKey, isAccountList)) ?? []
  },

  async saveAccounts(list: Account[]): Promise<void> {
    await SecureStore.setItemAsync(accountsKey, JSON.stringify(list))
  },

  async activeId(): Promise<string | null> {
    return SecureStore.getItemAsync(activeKey)
  },

  async setActiveId(id: string | null): Promise<void> {
    if (id === null) await SecureStore.deleteItemAsync(activeKey)
    else await SecureStore.setItemAsync(activeKey, id)
  },

  async tokens(id: string): Promise<Tokens | null> {
    return readJSON(tokensKey(id), isTokens)
  },

  async saveTokens(id: string, tokens: Tokens): Promise<void> {
    await SecureStore.setItemAsync(tokensKey(id), JSON.stringify(tokens))
  },

  async deleteTokens(id: string): Promise<void> {
    await SecureStore.deleteItemAsync(tokensKey(id))
  },

  async lockAfter(): Promise<number | null> {
    const v = await SecureStore.getItemAsync(lockAfterKey)
    if (v === null) return null

    const n = Number(v)
    return Number.isFinite(n) ? n : null
  },

  async setLockAfter(minutes: number): Promise<void> {
    await SecureStore.setItemAsync(lockAfterKey, String(minutes))
  },

  /** The version whose notice was put away on Home. */
  async dismissedUpdate(): Promise<string | null> {
    return SecureStore.getItemAsync(dismissedUpdateKey)
  },

  async setDismissedUpdate(version: string): Promise<void> {
    await SecureStore.setItemAsync(dismissedUpdateKey, version)
  },
}

export type AccountStore = typeof accountStore
