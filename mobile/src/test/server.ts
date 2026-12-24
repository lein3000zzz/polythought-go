import type { FetchLike } from '@/api/session'

type Handler = (req: {
  method: string
  path: string
  query: URLSearchParams
  headers: Headers
  body: unknown
}) => Response | Promise<Response>

export const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })

export const apiError = (status: number, code: string, message = code) =>
  json({ error: { code, message } }, status)

/**
 * A fake Polythought server for tests: routes by "METHOD /path" under /api/v1, and a log
 * of every request with the bearer token it carried.
 */
export function fakeServer(origin = 'https://polythought.example.com') {
  const routes = new Map<string, Handler>([
    // Asked before each refresh, to know the server is there.
    ['GET /version', () => json({ version: '0.2.0', compatibility: 1 })],
  ])
  const log: { method: string; path: string; token?: string }[] = []

  const fetch: FetchLike = async (url, init) => {
    const u = new URL(url)
    if (u.origin !== origin) throw new TypeError(`Network request failed: ${url}`)

    const method = (init.method ?? 'GET').toUpperCase()
    const path = u.pathname.replace(/^\/api\/v1/, '')
    const headers = new Headers(init.headers)
    const token = headers.get('Authorization')?.replace(/^Bearer /, '')
    log.push({ method, path, token })

    const handler =
      routes.get(`${method} ${path}`) ??
      [...routes.entries()].find(([k]) => matches(k, `${method} ${path}`))?.[1]
    if (!handler) return apiError(404, 'not_found')

    const body = typeof init.body === 'string' ? JSON.parse(init.body) : undefined
    return handler({ method, path, query: u.searchParams, headers, body })
  }

  return {
    origin,
    fetch,
    log,
    on(route: string, handler: Handler) {
      routes.set(route, handler)
    },
  }
}

// Route patterns with :params, such as DELETE /me/devices/:id.
function matches(pattern: string, actual: string) {
  const p = pattern.split('/')
  const a = actual.split('/')
  return p.length === a.length && p.every((s, i) => s.startsWith(':') || s === a[i])
}
