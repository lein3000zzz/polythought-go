import { ApiError, NetworkError } from '@/api/errors'
import { appFetch, send, type FetchLike } from '@/api/http'
import type { components } from '@/api/schema'
import { isDeviceTokens, tokensFrom, type Tokens } from '@/api/session'

import type { Server } from './server'
import type { Account } from './store'

type DeviceTokens = components['schemas']['DeviceTokens']
type User = components['schemas']['User']

export type Credentials =
  { kind: 'password'; email: string; password: string } | { kind: 'code'; code: string }

export type SignInDeps = {
  /** Makes a signing key under the alias, giving its public key: SPKI DER in base64. */
  createKey(alias: string): Promise<string>
  deleteKey(alias: string): Promise<void>
  /** What the phone calls itself, such as Pixel 9. */
  deviceName: string
  newId(): string
  fetch?: FetchLike
  now?: () => number
}

/** The key could not be made: the phone has no screen lock. */
export class NoScreenLockError extends Error {
  constructor() {
    super(
      'This phone has no screen lock. The app keeps a key for each account that only your ' +
        'fingerprint, face or screen lock unlocks, so set a screen lock in Android Settings, ' +
        'Security, then try again.',
    )
    this.name = 'NoScreenLockError'
  }
}

/** The longest name the server takes for a phone. */
const maxDeviceName = 64

/**
 * Signs the phone in to a server as a new device: makes a signing key for the account
 * in the keystore, and sends its public key with the email and password, or the pairing
 * code. The key is deleted again if the server refuses.
 */
export async function signIn(
  server: Server,
  credentials: Credentials,
  deps: SignInDeps,
): Promise<{ account: Account; tokens: Tokens }> {
  const fetchImpl = deps.fetch ?? appFetch
  const now = deps.now ?? Date.now

  const id = deps.newId()
  const keyAlias = `polythought-account-${id}`

  let signingKey: string
  try {
    signingKey = await deps.createKey(keyAlias)
  } catch (e) {
    if (codeOf(e) === 'ERR_NO_SCREEN_LOCK') throw new NoScreenLockError()
    throw e
  }

  const name = deps.deviceName.trim().slice(0, maxDeviceName) || 'Android phone'
  const device = { name, platform: 'android', signingKey }
  const [path, body] =
    credentials.kind === 'password'
      ? ['login', { email: credentials.email.trim(), password: credentials.password, ...device }]
      : ['pair', { code: credentials.code, ...device }]

  let issued: DeviceTokens
  try {
    const answer = await postJSON(fetchImpl, `${server.origin}/api/v1/devices/${path}`, body)
    if (!isDeviceTokens(answer) || typeof answer.device?.id !== 'string') {
      throw new NetworkError(new Error('not a sign-in answer'))
    }
    issued = answer
  } catch (e) {
    await deps.deleteKey(keyAlias).catch(() => undefined)
    throw e
  }

  const tokens = tokensFrom(issued, now())

  const account: Account = {
    id,
    server: server.origin,
    host: server.host,
    insecure: server.insecure,
    deviceId: issued.device.id,
    deviceName: issued.device.name,
    keyAlias,
    addedAt: new Date(now()).toISOString(),
  }

  // Who signed in, to name the account: a pairing code does not say. Without it the
  // account goes by its server.
  const me = await getJSON<User>(fetchImpl, `${server.origin}/api/v1/me`, tokens.accessToken).catch(
    () => undefined,
  )
  if (me) {
    account.email = me.email
    account.userId = me.id
  }

  return { account, tokens }
}

async function postJSON(fetchImpl: FetchLike, url: string, body: unknown): Promise<unknown> {
  const response = await send(fetchImpl, url, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
    body: JSON.stringify(body),
  })

  const data: unknown = await response.json().catch(() => undefined)
  if (!response.ok) throw new ApiError(response.status, data)

  return data
}

async function getJSON<T>(fetchImpl: FetchLike, url: string, token: string): Promise<T> {
  const response = await send(fetchImpl, url, {
    headers: { Accept: 'application/json', Authorization: `Bearer ${token}` },
  })
  if (!response.ok) throw new ApiError(response.status, undefined)

  return (await response.json()) as T
}

function codeOf(e: unknown): string | undefined {
  if (typeof e === 'object' && e !== null && 'code' in e && typeof e.code === 'string') {
    return e.code
  }
  return undefined
}
