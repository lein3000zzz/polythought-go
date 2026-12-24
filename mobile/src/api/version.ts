import { NetworkError } from './errors'
import type { FetchLike } from './session'

/**
 * The level of the API this app is built against: the server's AppCompatibility
 * (internal/adapters/httpapi/version.go). An app and a server work together only at the
 * same level.
 */
export const appCompatibility = 1

export type ServerVersion = { version: string; compatibility: number }

/** Why the app cannot use a server, for people; undefined when it can. */
export function compatibilityProblem(
  server: ServerVersion,
  app: number = appCompatibility,
): string | undefined {
  if (server.compatibility === app) return undefined

  const runs = server.version === 'dev' ? 'a development build' : `version ${server.version}`

  return server.compatibility < app
    ? `This server runs ${runs}, which is older than this app works with. Ask its admin to update it.`
    : `This server runs ${runs}, which is newer than this app works with. Update the app.`
}

export class IncompatibleServerError extends Error {
  constructor(message: string) {
    super(message)
    this.name = 'IncompatibleServerError'
  }
}

const notPolythought =
  'No Polythought server answered at that address. Check it, and that the server is up.'

/**
 * Asks a server its version, with no sign-in, and checks the app can work with it,
 * throwing IncompatibleServerError, with what to do, when it cannot.
 */
export async function checkServer(
  origin: string,
  fetchImpl: FetchLike = (url, init) => fetch(url, init),
  timeoutMs = 15_000,
): Promise<ServerVersion> {
  const abort = new AbortController()
  const timer = setTimeout(() => abort.abort(), timeoutMs)

  let response: Response
  try {
    response = await fetchImpl(`${origin}/api/v1/version`, {
      headers: { Accept: 'application/json' },
      signal: abort.signal,
    })
  } catch (e) {
    throw new NetworkError(e)
  } finally {
    clearTimeout(timer)
  }

  // A server from before the app has no such route.
  if (response.status === 404) {
    throw new IncompatibleServerError(
      'This server is older than this app works with. Ask its admin to update it.',
    )
  }
  if (!response.ok) throw new IncompatibleServerError(notPolythought)

  const body: unknown = await response.json().catch(() => undefined)
  if (!isServerVersion(body)) throw new IncompatibleServerError(notPolythought)

  const problem = compatibilityProblem(body)
  if (problem) throw new IncompatibleServerError(problem)

  return body
}

function isServerVersion(v: unknown): v is ServerVersion {
  return (
    typeof v === 'object' &&
    v !== null &&
    'version' in v &&
    typeof v.version === 'string' &&
    'compatibility' in v &&
    typeof v.compatibility === 'number' &&
    Number.isInteger(v.compatibility)
  )
}
