import { apiError, fakeServer, json } from '@/test/server'

import { NetworkError, SignedOutError } from './errors'
import { refreshAhead, Session, type FetchLike, type Tokens } from './session'

/**
 * A server that issues tokens as the real one does: each refresh token works once, and
 * one used twice is refused and signs the phone out.
 */
function tokenServer() {
  const server = fakeServer()
  let issued = 0
  const valid = new Set(['pd_0'])
  const used = new Set<string>()
  let current = 'pdr_0'
  let revoked = false
  const refreshes: string[] = []

  server.on('POST /devices/refresh', async ({ body }) => {
    const { refreshToken } = body as { refreshToken: string }
    refreshes.push(refreshToken)
    // Slow enough for requests to meet while it is under way.
    await new Promise((r) => setTimeout(r, 20))

    if (used.has(refreshToken)) {
      revoked = true
      return apiError(401, 'unauthenticated', 'the refresh token was used already, so the phone was signed out')
    }
    if (revoked || refreshToken !== current) return apiError(401, 'unauthenticated')

    used.add(refreshToken)
    issued++
    current = `pdr_${issued}`
    valid.clear()
    valid.add(`pd_${issued}`)

    return json({
      device: { id: 'd1', name: 'Pixel', platform: 'android', createdAt: '', lastSeenAt: '', current: true },
      accessToken: `pd_${issued}`,
      refreshToken: current,
      tokenType: 'Bearer',
      expiresIn: 3600,
    })
  })

  server.on('GET /me', ({ headers }) => {
    const token = headers.get('Authorization')?.replace('Bearer ', '') ?? ''
    return !revoked && valid.has(token) ? json({ id: 'u1' }) : apiError(401, 'unauthenticated')
  })

  return {
    server,
    refreshes,
    revoke: () => {
      revoked = true
      valid.clear()
    },
  }
}

function session(
  fetchImpl: ReturnType<typeof fakeServer>['fetch'],
  tokens: Tokens,
  now = () => 1_000_000,
) {
  let saved: Tokens | null = tokens
  const signedOut: string[] = []

  const s = new Session({
    server: 'https://polythought.example.com',
    loadTokens: async () => saved,
    saveTokens: async (t) => {
      saved = t
    },
    onSignedOut: (reason) => signedOut.push(reason),
    fetch: fetchImpl,
    now,
  })

  return { s, signedOut, saved: () => saved }
}

const me = 'https://polythought.example.com/api/v1/me'

describe('Session', () => {
  it('sends the bearer token', async () => {
    const { server } = tokenServer()
    const { s } = session(server.fetch, { accessToken: 'pd_0', refreshToken: 'pdr_0', expiresAt: 5_000_000 })

    const res = await s.request(me)

    expect(res.status).toBe(200)
    expect(server.log).toEqual([{ method: 'GET', path: '/me', token: 'pd_0' }])
  })

  it('refreshes once for many requests at once when the token is about to end', async () => {
    const { server, refreshes } = tokenServer()
    // It ends within the minute the app refreshes ahead of.
    const { s, saved } = session(server.fetch, {
      accessToken: 'pd_0',
      refreshToken: 'pdr_0',
      expiresAt: 1_000_000 + refreshAhead - 1,
    })

    const results = await Promise.all(Array.from({ length: 8 }, () => s.request(me)))

    expect(results.map((r) => r.status)).toEqual(Array(8).fill(200))
    expect(refreshes).toEqual(['pdr_0'])
    expect(server.log.filter((l) => l.path === '/me').every((l) => l.token === 'pd_1')).toBe(true)
    // The new refresh token is kept, for the next time.
    expect(saved()).toEqual({ accessToken: 'pd_1', refreshToken: 'pdr_1', expiresAt: 1_000_000 + 3_600_000 })
  })

  it('refreshes once for many requests at once refused with 401, and tries each again', async () => {
    const { server, refreshes } = tokenServer()
    // The app thinks the token has an hour left; the server ended it.
    const { s } = session(server.fetch, { accessToken: 'pd_old', refreshToken: 'pdr_0', expiresAt: 5_000_000 })

    const results = await Promise.all(Array.from({ length: 8 }, () => s.request(me)))

    expect(results.map((r) => r.status)).toEqual(Array(8).fill(200))
    expect(refreshes).toEqual(['pdr_0'])
  })

  it('takes a token refreshed while its request was out, rather than refreshing again', async () => {
    const { server, refreshes } = tokenServer()
    // The old token's answer comes late, after the refresh below is done.
    const slow: FetchLike = async (url, init) => {
      if (new Headers(init.headers).get('Authorization') === 'Bearer pd_old') {
        await new Promise((r) => setTimeout(r, 60))
      }
      return server.fetch(url, init)
    }
    const { s } = session(slow, { accessToken: 'pd_old', refreshToken: 'pdr_0', expiresAt: 5_000_000 })

    const [res] = await Promise.all([s.request(me), s.refresh()])

    expect(res.status).toBe(200)
    expect(refreshes).toEqual(['pdr_0'])
    // Sent with the old token, then once more with the new one.
    expect(server.log.filter((l) => l.path === '/me').map((l) => l.token)).toEqual([
      'pd_old',
      'pd_1',
    ])
  })

  it('is signed out when the device was revoked', async () => {
    const { server, revoke } = tokenServer()
    const { s, signedOut } = session(server.fetch, { accessToken: 'pd_0', refreshToken: 'pdr_0', expiresAt: 5_000_000 })
    revoke()

    await expect(s.request(me)).rejects.toBeInstanceOf(SignedOutError)
    expect(signedOut).toEqual(['ended'])
    // Once signed out, nothing more is sent.
    const sent = server.log.length
    await expect(s.request(me)).rejects.toBeInstanceOf(SignedOutError)
    expect(server.log).toHaveLength(sent)
  })

  it('says so when a refresh token was used twice', async () => {
    const { server } = tokenServer()
    const first = session(server.fetch, { accessToken: 'pd_x', refreshToken: 'pdr_0', expiresAt: 5_000_000 })
    await first.s.refresh()

    // A copy of the old refresh token, spent again.
    const copy = session(server.fetch, { accessToken: 'pd_x', refreshToken: 'pdr_0', expiresAt: 5_000_000 })
    await expect(copy.s.refresh()).rejects.toMatchObject({ reason: 'copied' })
    expect(copy.signedOut).toEqual(['copied'])
  })

  it('keeps the refresh token when the server could not be reached, or was busy', async () => {
    const { server, refreshes } = tokenServer()
    let down = true
    const flaky = (url: string, init: RequestInit) =>
      down ? Promise.reject(new TypeError('Network request failed')) : server.fetch(url, init)
    const { s, signedOut, saved } = session(flaky, {
      accessToken: 'pd_0',
      refreshToken: 'pdr_0',
      expiresAt: 1_000_000,
    })

    await expect(s.request(me)).rejects.toBeInstanceOf(NetworkError)
    expect(saved()?.refreshToken).toBe('pdr_0')
    expect(signedOut).toEqual([])

    server.on('POST /devices/refresh', () => apiError(429, 'rate_limited'))
    down = false
    await expect(s.request(me)).rejects.toMatchObject({ code: 'rate_limited' })
    expect(saved()?.refreshToken).toBe('pdr_0')
    expect(signedOut).toEqual([])
    expect(refreshes).toEqual([])
  })

  it('is signed out with no tokens kept', async () => {
    const { server } = tokenServer()
    const signedOut: string[] = []
    const s = new Session({
      server: server.origin,
      loadTokens: async () => null,
      saveTokens: async () => undefined,
      onSignedOut: (r) => signedOut.push(r),
      fetch: server.fetch,
    })

    await expect(s.request(me)).rejects.toBeInstanceOf(SignedOutError)
    expect(signedOut).toEqual(['ended'])
    expect(server.log).toEqual([])
  })

  it('sends what openapi-fetch gives it: method, headers and body', async () => {
    const server = fakeServer()
    let got: unknown
    server.on('PUT /me/kill-switch', ({ body, headers }) => {
      got = { body, type: headers.get('Content-Type') }
      return json({ on: true, cancelled: 0, left: 0 })
    })
    const { s } = session(server.fetch, { accessToken: 'pd_0', refreshToken: 'pdr_0', expiresAt: 5_000_000 })

    const res = await s.fetch(
      new Request(`${server.origin}/api/v1/me/kill-switch`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ on: true }),
      }),
    )

    expect(res.status).toBe(200)
    expect(got).toEqual({ body: { on: true }, type: 'application/json' })
    expect(server.log[0]?.token).toBe('pd_0')
  })
})
