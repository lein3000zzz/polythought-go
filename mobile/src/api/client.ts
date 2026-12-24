import createClient from 'openapi-fetch'

import { ApiError, NetworkError, SignedOutError } from './errors'
import type { components, paths } from './schema'
import type { Session } from './session'

export type Schemas = components['schemas']

/** An account's API: its server's /api/v1, with its session's token. */
export function createApi(session: Session) {
  return createClient<paths>({
    baseUrl: `${session.server}/api/v1`,
    fetch: session.fetch,
  })
}

export type Api = ReturnType<typeof createApi>

type Result<T> = { data?: T; error?: unknown; response: Response }

/** Awaits an openapi-fetch request and gives its data, throwing ApiError on an error status. */
export async function call<T>(request: Promise<Result<T>>): Promise<T> {
  let result: Result<T>
  try {
    result = await request
  } catch (e) {
    if (e instanceof ApiError || e instanceof SignedOutError || e instanceof NetworkError) throw e
    if (e instanceof Error && e.name === 'AbortError') throw e
    throw new NetworkError(e)
  }

  const { data, error, response } = result
  if (!response.ok) throw new ApiError(response.status, error)

  return data as T
}
