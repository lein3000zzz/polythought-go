import { mockClock } from '@/test/mocks'
import { apiError, fakeServer, json } from '@/test/server'

import { NetworkError, SignedOutError } from './errors'
import type { FetchLike } from './http'
import { refreshAhead, repeatFor, Session, type Tokens } from './session'

/**
 * A server that issues tokens as the real one does (internal/core/services/auth/devices.go).
 * A refresh token works once. For a minute it is answered again, while nothing it gave was
 * used, and the new tokens replace those. Any other second use, or a use of a replaced
 * token, signs the phone out. Its clock is its own: mockClock is the phone's.
 */
function tokenServer() {
  const server = fakeServer()
  type Token = { parent?: string; usedAt?: number; replaced?: boolean }
  const access = new Map<string, Token>([['pd_0', {}]])
  const refresh = new Map<string, Token>([['pdr_0', {}]])
  const clock = { now: 0 }
  let issued = 0
  let revoked = false
  const refreshes: string[] = []

  /** Takes a refresh token, as it reaches the server. */
  const take = (token: string): Response => {
    const known = refresh.get(token)
    if (revoked || !known) return apiError(401, 'unauthenticated')

    const given = [...access, ...refresh].filter(([, t]) => t.parent === token)
    const again = known.usedAt !== undefined
    if (
      known.replaced ||
      (again &&
        (clock.now - known.usedAt! > 60_000 || given.some(([, t]) => t.usedAt !== undefined)))
    ) {
      revoked = true
      return apiError(
        401,
        'unauthenticated',
        'the refresh token was used already, so the phone was signed out',
      )
    }

    known.usedAt ??= clock.now
    for (const [name, t] of given) {
      access.delete(name)
      t.replaced = true
    }

    issued++
    access.set(`pd_${issued}`, { parent: token })
    refresh.set(`pdr_${issued}`, { parent: token })

    return json({
      device: {
        id: 'd1',
        name: 'Pixel',
        platform: 'android',
        createdAt: '',
        lastSeenAt: '',
        current: true,
      },
      accessToken: `pd_${issued}`,
      refreshToken: `pdr_${issued}`,
      tokenType: 'Bearer',
      expiresIn: 3600,
    })
  }

  server.on('POST /devices/refresh', async ({ body }) => {
    const { refreshToken } = body as { refreshToken: string }
    refreshes.push(refreshToken)
    // Slow enough for requests to meet while it is under way.
    await new Promise((r) => setTimeout(r, 20))
    return take(refreshToken)
  })

  server.on('GET /me', ({ headers }) => {
    const known = access.get(headers.get('Authorization')?.replace('Bearer ', '') ?? '')
    if (revoked || !known) return apiError(401, 'unauthenticated')
    known.usedAt ??= clock.now
    return json({ id: 'u1' })
  })

  return {
    server,
    refreshes,
    clock,
    isRevoked: () => revoked,
    revoke: () => {
      revoked = true
    },
  }
}

/** Lets time pass, for the phone and the server alike. */
async function pass(ms: number, server: { clock: { now: number } }) {
  for (let left = ms; left > 0; left -= 100) {
    mockClock.elapsed += 100
    server.clock.now += 100
    await jest.advanceTimersByTimeAsync(100)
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
    const { s } = session(server.fetch, {
      accessToken: 'pd_0',
      refreshToken: 'pdr_0',
      expiresAt: 5_000_000,
    })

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
    // The old token still works meanwhile, so nobody waits; then the new one is used.
    expect(server.log.filter((l) => l.path === '/me').every((l) => l.token === 'pd_0')).toBe(true)
    await s.refresh()
    await s.request(me)
    expect(server.log.at(-1)?.token).toBe('pd_1')
    expect(refreshes).toEqual(['pdr_0'])
    // The new refresh token is kept, for the next time.
    expect(saved()).toEqual({
      accessToken: 'pd_1',
      refreshToken: 'pdr_1',
      expiresAt: 1_000_000 + 3_600_000,
    })
  })

  it('refreshes once for many requests at once refused with 401, and tries each again', async () => {
    const { server, refreshes } = tokenServer()
    // The app thinks the token has an hour left; the server ended it.
    const { s } = session(server.fetch, {
      accessToken: 'pd_old',
      refreshToken: 'pdr_0',
      expiresAt: 5_000_000,
    })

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
    const { s } = session(slow, {
      accessToken: 'pd_old',
      refreshToken: 'pdr_0',
      expiresAt: 5_000_000,
    })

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
    const { s, signedOut } = session(server.fetch, {
      accessToken: 'pd_0',
      refreshToken: 'pdr_0',
      expiresAt: 5_000_000,
    })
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
    const first = session(server.fetch, {
      accessToken: 'pd_x',
      refreshToken: 'pdr_0',
      expiresAt: 5_000_000,
    })
    await first.s.refresh()
    // The phone had the answer, and used it.
    await first.s.request(me)

    // A copy of the old refresh token, spent again.
    const copy = session(server.fetch, {
      accessToken: 'pd_x',
      refreshToken: 'pdr_0',
      expiresAt: 5_000_000,
    })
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

  it('stores new tokens before it uses them, and asks for no others when it could not', async () => {
    const { server, refreshes } = tokenServer()
    let stored: Tokens = { accessToken: 'pd_0', refreshToken: 'pdr_0', expiresAt: 1_000_000 }
    let full = false
    const s = new Session({
      server: server.origin,
      loadTokens: async () => stored,
      saveTokens: async (t) => {
        if (full && !t.refreshSent) throw new Error('no space')
        stored = t
      },
      onSignedOut: () => undefined,
      fetch: server.fetch,
      now: () => 1_000_000,
    })

    full = true
    await expect(s.request(me)).rejects.toThrow('no space')
    expect(server.log.some((l) => l.token === 'pd_1')).toBe(false)

    full = false
    expect((await s.request(me)).status).toBe(200)
    expect(stored).toMatchObject({ accessToken: 'pd_1', refreshToken: 'pdr_1' })
    expect(refreshes).toEqual(['pdr_0'])
  })

  it('does not send a refresh token it could not mark as sent', async () => {
    const { server, refreshes } = tokenServer()
    const s = new Session({
      server: server.origin,
      loadTokens: async () => ({ accessToken: 'pd_0', refreshToken: 'pdr_0', expiresAt: 0 }),
      saveTokens: async () => Promise.reject(new Error('no space')),
      onSignedOut: () => undefined,
      fetch: server.fetch,
    })

    await expect(s.request(me)).rejects.toThrow('no space')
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
    const { s } = session(server.fetch, {
      accessToken: 'pd_0',
      refreshToken: 'pdr_0',
      expiresAt: 5_000_000,
    })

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

  describe('with no answer to a refresh', () => {
    const ended = { accessToken: 'pd_0', refreshToken: 'pdr_0', expiresAt: 1_000_000 }
    const failed = (): Promise<Response> => Promise.reject(new TypeError('Network request failed'))

    beforeEach(() => jest.useFakeTimers())
    afterEach(() => {
      jest.clearAllTimers()
      jest.useRealTimers()
    })

    /** A line to the server that loses the answers to the first `n` refreshes, which it took. */
    function losing(
      tokens: ReturnType<typeof tokenServer>,
      n: number,
      instead: () => Promise<Response> = failed,
    ) {
      let left = n
      const impl: FetchLike = async (url, init) => {
        const answer = await tokens.server.fetch(url, init)
        return url.endsWith('/refresh') && left-- > 0 ? instead() : answer
      }
      return impl
    }

    const sentTimes = (tokens: ReturnType<typeof tokenServer>, impl: FetchLike) => {
      const times: number[] = []
      const start = mockClock.elapsed
      const wrapped: FetchLike = (url, init) => {
        if (url.endsWith('/refresh')) times.push(mockClock.elapsed - start)
        return impl(url, init)
      }
      return { times, wrapped }
    }

    it.each([1, 2])('asks again after %i lost, and uses the last answer', async (n) => {
      const tokens = tokenServer()
      const { s, saved, signedOut } = session(losing(tokens, n), ended)

      const asking = s.request(me)
      await pass(5000, tokens)

      expect((await asking).status).toBe(200)
      expect(tokens.refreshes).toEqual(Array(n + 1).fill('pdr_0'))
      expect(tokens.server.log.at(-1)?.token).toBe(`pd_${n + 1}`)
      expect(saved()).toEqual({
        accessToken: `pd_${n + 1}`,
        refreshToken: `pdr_${n + 1}`,
        expiresAt: 1_000_000 + 3_600_000,
      })
      expect(signedOut).toEqual([])

      // And the next refresh, an hour on, is a first one again.
      const next = s.refresh()
      await pass(1000, tokens)
      expect((await next).refreshToken).toBe(`pdr_${n + 2}`)
      expect(tokens.isRevoked()).toBe(false)
    })

    it.each([
      [
        'a proxy’s error page',
        async () => new Response('<html>Bad gateway</html>', { status: 502 }),
      ],
      ['a proxy’s 401', async () => new Response('<html>Sign in</html>', { status: 401 })],
      ['a Wi-Fi page', async () => new Response('<html>Welcome</html>', { status: 200 })],
      ['silence', () => new Promise<Response>(() => undefined)],
    ])('asks again after %s', async (_, instead) => {
      const tokens = tokenServer()
      const { s, signedOut } = session(losing(tokens, 1, instead), ended)
      const asking = s.request(me)
      await pass(18_000, tokens)
      expect((await asking).status).toBe(200)
      expect(tokens.refreshes).toHaveLength(2)
      expect(signedOut).toEqual([])
    })

    it.each([
      ['at once', failed],
      ['in silence', () => new Promise<Response>(() => undefined)],
    ])('gives up 45 seconds after it was first sent, each failing %s', async (_, instead) => {
      const tokens = tokenServer()
      const { times, wrapped } = sentTimes(tokens, losing(tokens, 99, instead))
      const { s, signedOut } = session(wrapped, ended)

      const asking = s.request(me).catch((e: unknown) => e)
      await pass(90_000, tokens)

      expect(await asking).toBeInstanceOf(NetworkError)
      expect(times.length).toBeGreaterThan(2)
      expect(Math.max(...times)).toBeLessThanOrEqual(repeatFor)
      // Each request ended within the server's minute, so none arrives after it.
      expect(tokens.isRevoked()).toBe(false)

      // Past that, nothing more is sent, and the account signs in again.
      const sent = times.length
      await expect(s.request(me)).rejects.toMatchObject({ reason: 'interrupted' })
      expect(signedOut).toEqual(['interrupted'])
      await pass(5000, tokens)
      expect(times).toHaveLength(sent)
    })

    it('uses the old access token meanwhile, and after, until it ends', async () => {
      const tokens = tokenServer()
      const { times, wrapped } = sentTimes(tokens, losing(tokens, 99))
      let now = 1_000_000
      const { s, signedOut } = session(wrapped, { ...ended, expiresAt: now + 59_000 }, () => now)

      for (let i = 0; i < 6; i++) {
        // Nobody waits for the refresh: the kill switch goes at once.
        expect((await s.request(me)).status).toBe(200)
        await pass(9000, tokens)
        now += 9000
      }
      const sent = times.length
      expect((await s.request(me)).status).toBe(200)
      expect(
        new Set(tokens.server.log.filter((l) => l.path === '/me').map((l) => l.token)),
      ).toEqual(new Set(['pd_0']))
      expect(signedOut).toEqual([])

      now += 5000
      await expect(s.request(me)).rejects.toMatchObject({ reason: 'interrupted' })
      expect(times).toHaveLength(sent)
    })

    /** The app closed as its first refresh was out: what it stored, for a new session. */
    async function closed(tokens: ReturnType<typeof tokenServer>) {
      const first = session(
        losing(tokens, 1, () => new Promise(() => undefined)),
        ended,
      )
      void first.s.refresh().catch(() => undefined)
      await pass(200, tokens)
      jest.clearAllTimers()
      expect(tokens.refreshes).toEqual(['pdr_0'])
      expect(first.saved()?.refreshSent).toEqual({ at: expect.any(Number) as number, boot: 7 })
      // As storage gives it back.
      return JSON.parse(JSON.stringify(first.saved())) as Tokens
    }

    it('asks again when the app was closed in between', async () => {
      const tokens = tokenServer()
      const kept = await closed(tokens)
      await pass(20_000, tokens)

      const again = session(tokens.server.fetch, kept)
      const asking = again.s.request(me)
      await pass(1000, tokens)
      expect((await asking).status).toBe(200)
      expect(again.saved()?.refreshToken).toBe('pdr_2')
    })

    it('counts from the first sending, also over a restart of the app', async () => {
      const tokens = tokenServer()
      const kept = await closed(tokens)
      await pass(30_000, tokens)

      const { times, wrapped } = sentTimes(tokens, losing(tokens, 99))
      const again = session(wrapped, kept)
      const asking = again.s.request(me).catch(() => undefined)
      await pass(60_000, tokens)
      await asking
      expect(times.length).toBeGreaterThan(0)
      expect(Math.max(...times)).toBeLessThanOrEqual(repeatFor - 30_000)
    })

    it.each<[string, () => void, Tokens['refreshSent']]>([
      ['more than 45 seconds later', () => (mockClock.elapsed += repeatFor + 1), undefined],
      // Its running time began anew, and is by now past the time it was sent at.
      ['after the phone restarted', () => Object.assign(mockClock, { boot: 8 }), undefined],
      ['when the running time went back', () => (mockClock.elapsed = 10), undefined],
      ['when Android does not say which start it is', () => (mockClock.boot = null), undefined],
      ['when it was kept with no time', () => undefined, true],
    ])('does not ask again %s', async (_, happens, kept) => {
      const tokens = tokenServer()
      const stored = await closed(tokens)
      happens()

      const again = session(tokens.server.fetch, kept ? { ...stored, refreshSent: kept } : stored)
      await expect(again.s.request(me)).rejects.toMatchObject({ reason: 'interrupted' })
      expect(tokens.refreshes).toHaveLength(1)
    })

    it('marks a token with no time when Android does not say which start it is', async () => {
      mockClock.boot = null
      const tokens = tokenServer()
      const { s, saved } = session(losing(tokens, 99), ended)
      const asking = s.request(me).catch((e: unknown) => e)
      await pass(5000, tokens)
      expect(await asking).toBeInstanceOf(NetworkError)
      expect(saved()?.refreshSent).toBe(true)
      expect(tokens.refreshes).toHaveLength(1)
    })

    it('ends a request before the next, and ignores its late answer', async () => {
      const tokens = tokenServer()
      let late: (() => void) | undefined
      const signals: (AbortSignal | null | undefined)[] = []
      const impl: FetchLike = async (url, init) => {
        if (!url.endsWith('/refresh')) return tokens.server.fetch(url, init)
        // The one before is ended by the time this one goes.
        expect(signals.every((x) => x?.aborted)).toBe(true)
        signals.push(init.signal)
        const answer = await tokens.server.fetch(url, init)
        if (signals.length > 1) return answer
        return new Promise((resolve) => {
          late = () => resolve(answer)
        })
      }
      const { s, saved, signedOut } = session(impl, ended)

      const asking = s.request(me)
      await pass(17_000, tokens)
      expect((await asking).status).toBe(200)
      expect(signals).toHaveLength(2)

      // The first answer's tokens were replaced: used, they would sign the phone out.
      late!()
      await pass(1000, tokens)
      expect(saved()).toMatchObject({ accessToken: 'pd_2', refreshToken: 'pdr_2' })
      expect((await s.request(me)).status).toBe(200)
      expect(tokens.server.log.at(-1)?.token).toBe('pd_2')
      expect(tokens.isRevoked()).toBe(false)
      expect(signedOut).toEqual([])
    })

    it.each([
      ['while it waits to ask again', 500],
      ['while it asks again', 1010],
    ])('stops when the account is signed out %s', async (_, after) => {
      const tokens = tokenServer()
      const { s, saved, signedOut } = session(losing(tokens, 1), ended)
      const asking = s.request(me).catch((e: unknown) => e)
      await pass(100, tokens)
      mockClock.elapsed += after - 100
      await jest.advanceTimersByTimeAsync(after - 100)
      const sent = tokens.refreshes.length
      const kept = saved()

      s.close()
      expect(await asking).toBeInstanceOf(SignedOutError)
      await pass(60_000, tokens)

      expect(tokens.refreshes).toHaveLength(sent)
      expect(saved()).toEqual(kept)
      // Whoever closed it knows: it is not told of it.
      expect(signedOut).toEqual([])
      expect(jest.getTimerCount()).toBe(0)
    })

    it('ends the request that is out when the account is signed out', async () => {
      const tokens = tokenServer()
      let out: AbortSignal | null | undefined
      const { s } = session((url, init) => {
        if (!url.endsWith('/refresh')) return tokens.server.fetch(url, init)
        out = init.signal
        return new Promise(() => undefined)
      }, ended)
      const asking = s.request(me).catch((e: unknown) => e)
      await pass(100, tokens)
      expect(out?.aborted).toBe(false)

      s.close()
      // At once, with no timer to wait for.
      expect(await asking).toBeInstanceOf(SignedOutError)
      expect(out?.aborted).toBe(true)
    })

    it('does not ask again when the phone slept past the time while it waited', async () => {
      const tokens = tokenServer()
      const { s } = session(losing(tokens, 99), ended)
      const asking = s.request(me).catch((e: unknown) => e)
      await pass(200, tokens)
      expect(tokens.refreshes).toHaveLength(1)

      // Asleep, its running time goes on and its timers do not.
      mockClock.elapsed += 10 * 60_000
      await pass(2000, tokens)
      expect(await asking).toBeInstanceOf(NetworkError)
      expect(tokens.refreshes).toHaveLength(1)
    })

    it('never asks again after the server refused', async () => {
      const tokens = tokenServer()
      const { s, signedOut } = session(losing(tokens, 1), ended)
      const asking = s.request(me).catch((e: unknown) => e)
      await pass(500, tokens)
      tokens.revoke()
      await pass(60_000, tokens)

      expect(await asking).toMatchObject({ reason: 'ended' })
      expect(signedOut).toEqual(['ended'])
      expect(tokens.refreshes).toHaveLength(2)
    })

    it('does not take "try later" for an unused token once an answer was lost', async () => {
      const tokens = tokenServer()
      let answers = 0
      const impl: FetchLike = async (url, init) => {
        if (!url.endsWith('/refresh')) return tokens.server.fetch(url, init)
        answers++
        if (answers === 2) return apiError(429, 'rate_limited')
        const answer = await tokens.server.fetch(url, init)
        return answers === 1 ? failed() : answer
      }
      const { s, saved } = session(impl, ended)

      const asking = s.request(me).catch((e: unknown) => e)
      await pass(2000, tokens)
      expect(await asking).toMatchObject({ code: 'rate_limited' })
      // Still marked, with the time it was first sent: the minute counts from there.
      expect(saved()?.refreshSent).toEqual({ at: 1_000_100, boot: 7 })

      const later = s.request(me)
      await pass(1000, tokens)
      expect((await later).status).toBe(200)
    })

    it('does not ask again when it could not store the answer', async () => {
      const tokens = tokenServer()
      let stored: Tokens = ended
      let full = true
      const s = new Session({
        server: tokens.server.origin,
        loadTokens: async () => stored,
        saveTokens: async (t) => {
          if (full && !t.refreshSent) throw new Error('no space')
          stored = t
        },
        onSignedOut: () => undefined,
        fetch: tokens.server.fetch,
        now: () => 1_000_000,
      })
      const asking = s.request(me).catch((e: unknown) => e)
      await pass(30_000, tokens)
      expect(await asking).toMatchObject({ message: 'no space' })
      expect(tokens.refreshes).toHaveLength(1)

      full = false
      expect((await s.request(me)).status).toBe(200)
      expect(stored.refreshToken).toBe('pdr_1')
      expect(tokens.refreshes).toHaveLength(1)
    })
  })
})
