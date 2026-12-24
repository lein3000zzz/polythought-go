import { AbortedError, NetworkError, RedirectError, requestError } from './errors'

export type FetchLike = (url: string, init: RequestInit) => Promise<Response>

/** How long a request may take, its answer read whole. */
export const requestTimeout = 30_000

export const appFetch: FetchLike = (url, init) => fetch(url, init)

/**
 * Sends a request and reads its answer whole, within a time: past it, it fails as if the
 * server were out of reach, whether or not the server took it. Redirects are refused. Every
 * request of the app goes through here, but for the event stream, which openStream opens.
 */
export async function send(
  impl: FetchLike,
  url: string,
  init: RequestInit = {},
  timeout = requestTimeout,
): Promise<Response> {
  const abort = new AbortController()

  return within(timeout, init.signal, abort, async () => {
    const response = await impl(url, { ...init, signal: abort.signal, redirect: 'manual' })
    refuseRedirect(response, url)

    const text = await response.text()
    const empty = [204, 205, 304].includes(response.status)

    return new Response(empty ? null : text, {
      status: response.status,
      statusText: response.statusText,
      headers: response.headers,
    })
  })
}

export type OpenStream = { response: Response; close(): void }

/** Opens an answer that goes on: only its start has a time limit. close() or `signal` ends it. */
export async function openStream(
  impl: FetchLike,
  url: string,
  init: RequestInit = {},
  timeout = requestTimeout,
): Promise<OpenStream> {
  const abort = new AbortController()
  const close = () => abort.abort()

  const response = await within(timeout, init.signal, abort, async () => {
    const r = await impl(url, { ...init, signal: abort.signal, redirect: 'manual' })
    refuseRedirect(r, url)
    return r
  })
  if (init.signal?.aborted) close()
  else init.signal?.addEventListener('abort', close, { once: true })

  return { response, close }
}

/** Waits for work no longer than `ms`, ending it through `abort` when it takes longer. */
async function within<T>(
  ms: number,
  outer: AbortSignal | null | undefined,
  abort: AbortController,
  work: () => Promise<T>,
): Promise<T> {
  if (outer?.aborted) throw new AbortedError()

  let stop!: (e: Error) => void
  const stopped = new Promise<never>((_, reject) => {
    stop = reject
  })
  // Not left to the fetch to notice: one that never settles must not hold its caller.
  const timer = setTimeout(() => stop(new NetworkError(new Error('timed out'))), ms)
  const onOuter = () => stop(new AbortedError())
  outer?.addEventListener('abort', onOuter)

  const working = work()
  try {
    return await Promise.race([stopped, working])
  } catch (e) {
    // Whatever failed, the answer is no longer wanted.
    working.catch(() => undefined)
    abort.abort()
    throw requestError(e)
  } finally {
    clearTimeout(timer)
    outer?.removeEventListener('abort', onOuter)
  }
}

const redirects = new Set([301, 302, 303, 307, 308])

function refuseRedirect(response: Response, url: string) {
  if (!redirects.has(response.status)) return

  // Its origin alone: the rest is not for people, and may hold anything.
  const origin = /^https?:\/\/[a-z0-9.:[\]-]{1,260}(?=[/?#]|$)/i
  const to = origin.exec(response.headers.get('Location') ?? '')?.[0].toLowerCase()

  throw new RedirectError(to && to !== origin.exec(url)?.[0].toLowerCase() ? to : undefined)
}
