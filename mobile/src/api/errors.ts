import type { components } from './schema'

type ErrorDetail = components['schemas']['ErrorDetail']

/**
 * A failed API call. `code` is the server's stable error code, or `http_<status>` when
 * the answer was not one of its JSON errors, such as a proxy's error page.
 */
export class ApiError extends Error {
  readonly status: number
  readonly code: string

  constructor(status: number, body: unknown) {
    const detail = errorDetail(body)

    super(detail?.message ?? `The server answered ${status}`)
    this.name = 'ApiError'
    this.status = status
    this.code = detail?.code ?? `http_${status}`
  }
}

function errorDetail(body: unknown): ErrorDetail | undefined {
  if (typeof body !== 'object' || body === null || !('error' in body)) return undefined

  const detail = body.error
  if (typeof detail !== 'object' || detail === null) return undefined
  if (!('code' in detail) || typeof detail.code !== 'string') return undefined
  if (!('message' in detail) || typeof detail.message !== 'string') return undefined

  return detail as ErrorDetail
}

/** The server was not reached, or its answer was lost on the way. */
export class NetworkError extends Error {
  constructor(cause?: unknown) {
    super('Could not reach the server.', { cause })
    this.name = 'NetworkError'
  }
}

/**
 * The server answered with a redirect, which is never followed: it could send a password
 * or a token on to anyone. `to` is the address it points at, if it is another one.
 */
export class RedirectError extends Error {
  constructor(to?: string) {
    super(
      to
        ? `This address leads on to ${to}, and the app sends nothing to an address you did not ` +
            'type. If that one is right, add the account with it.'
        : 'This server answered with a redirect, which the app does not follow. Check the ' +
            'address, and type the one your browser ends at.',
    )
    this.name = 'RedirectError'
  }
}

/**
 * No answer came to a request the server may have taken, and may still be at work on: its
 * message says what may be so, and never that it is done, or that it is not.
 */
export class UnansweredError extends Error {
  constructor(message: string, cause: unknown) {
    super(message, { cause })
    this.name = 'UnansweredError'
  }
}

/** Whether an error leaves open what became of the request: no answer, or only a proxy's. */
export function isUnanswered(e: unknown): boolean {
  return e instanceof NetworkError || (e instanceof ApiError && /^http_5/.test(e.code))
}

/** A request ended by whoever asked for it. */
export class AbortedError extends Error {
  constructor() {
    super('The request was ended.')
    this.name = 'AbortError'
  }
}

/** A failed request's error: the app's own as it is, any other as the network's. */
export function requestError(e: unknown): Error {
  if (
    e instanceof ApiError ||
    e instanceof NetworkError ||
    e instanceof RedirectError ||
    e instanceof SignedOutError ||
    (e instanceof Error && e.name === 'AbortError')
  ) {
    return e
  }
  return new NetworkError(e)
}

/** Why an account is signed out on this phone. */
export type SignedOutReason = 'ended' | 'copied' | 'revoked' | 'interrupted'

/** The account's phone was signed out: its tokens no longer work. */
export class SignedOutError extends Error {
  readonly reason: SignedOutReason

  constructor(reason: SignedOutReason) {
    super(signedOutMessages[reason])
    this.name = 'SignedOutError'
    this.reason = reason
  }
}

export const signedOutMessages: Record<SignedOutReason, string> = {
  ended:
    'This phone was signed out of the account: it was not used for a while, the password ' +
    'changed, or someone signed it out. Sign in again to go on.',
  copied:
    'This phone was signed out to keep the account safe: its sign-in was used twice, as if ' +
    'copied. Sign in again to go on.',
  revoked: 'This phone was signed out of the account. Sign in again to go on.',
  interrupted:
    'This phone was signed out of the account: the app or the connection stopped while it ' +
    'renewed its sign-in, and it got no answer in time. Sign in again to go on.',
}

// Messages of the app's own for the codes people meet on a phone. Others keep the
// server's words, which say what was wrong.
const codeMessages: Record<string, string> = {
  step_up_required:
    'This needs to be confirmed on this phone with your fingerprint or screen lock, which ' +
    'this version of the app cannot do yet. Do it in a browser.',
  step_up_invalid:
    'The server did not take this phone’s confirmation. Try again, or do it in a browser.',
  browser_only: 'This can only be done in a browser, signed in to Polythought.',
  unauthenticated: 'This phone was signed out of the account. Sign in again to go on.',
  rate_limited: 'Too many tries. Wait a minute, then try again.',
  device_limit:
    'This account has as many phones as the server allows. Sign one out at Settings, ' +
    'Devices in a browser, then try again.',
  invalid_pairing_code:
    'That pairing code is wrong, used or expired. Make a new one at Settings, Devices in a ' +
    'browser.',
  user_disabled: 'This account is disabled. Ask the server’s admin.',
  email_not_verified: 'Verify your email address first, from the link the server sent you.',
}

const appWorded = new Set([
  'IncompatibleServerError',
  'NoScreenLockError',
  'NotStoredError',
  'RedirectError',
  'RevokeFailedError',
  'UnansweredError',
])

/** A message for people: the app's own for what a phone meets, else the server's. */
export function errorMessage(error: unknown): string {
  if (error instanceof SignedOutError) return error.message
  // The app's own errors that say what to do in their message.
  if (error instanceof Error && appWorded.has(error.name)) return error.message
  if (error instanceof NetworkError) {
    return 'Could not reach the server. Check your connection and try again.'
  }
  if (!(error instanceof ApiError)) return 'Something went wrong. Try again.'

  const own = codeMessages[error.code]
  if (own) return own

  if (error.code.startsWith('http_')) {
    return error.status >= 500
      ? 'The server had a problem. Try again in a moment.'
      : `The server answered ${error.status}.`
  }

  return error.message.charAt(0).toUpperCase() + error.message.slice(1)
}
