import { mockKeystore } from '@/test/mocks'
import { apiError, fakeServer, json } from '@/test/server'

import { parseServerAddress } from './server'
import { NoScreenLockError, signIn, type SignInDeps } from './signIn'

const issued = {
  device: {
    id: 'dev-1',
    name: 'Pixel 9',
    platform: 'android',
    createdAt: '2026-12-12T10:00:00Z',
    lastSeenAt: '2026-12-12T10:00:00Z',
    current: true,
  },
  accessToken: 'pd_1',
  refreshToken: 'pdr_1',
  tokenType: 'Bearer',
  expiresIn: 3600,
}

function deps(fetch: SignInDeps['fetch'], more: Partial<SignInDeps> = {}): SignInDeps {
  return {
    createKey: async (alias) => {
      mockKeystore.add(alias)
      return 'PUBLIC-KEY'
    },
    deleteKey: async (alias) => {
      mockKeystore.delete(alias)
    },
    deviceName: '  Pixel 9  ',
    newId: () => 'id-1',
    fetch,
    now: () => 1_000_000,
    ...more,
  }
}

const server = () => {
  const s = parseServerAddress('https://polythought.example.com')
  if (!s.ok) throw new Error(s.error)
  return s.value
}

describe('signIn', () => {
  it('signs in by email and password with a new key, and names the account', async () => {
    const fake = fakeServer()
    let sent: unknown
    fake.on('POST /devices/login', ({ body }) => {
      sent = body
      return json(issued)
    })
    fake.on('GET /me', () => json({ id: 'user-1', email: 'ada@example.com' }))

    const { account, tokens } = await signIn(
      server(),
      { kind: 'password', email: ' ada@example.com ', password: 'pw' },
      deps(fake.fetch),
    )

    expect(sent).toEqual({
      email: 'ada@example.com',
      password: 'pw',
      name: 'Pixel 9',
      platform: 'android',
      signingKey: 'PUBLIC-KEY',
    })
    expect(account).toEqual({
      id: 'id-1',
      server: 'https://polythought.example.com',
      host: 'polythought.example.com',
      insecure: false,
      email: 'ada@example.com',
      userId: 'user-1',
      deviceId: 'dev-1',
      deviceName: 'Pixel 9',
      keyAlias: 'polythought-account-id-1',
      addedAt: new Date(1_000_000).toISOString(),
    })
    expect(tokens).toEqual({
      accessToken: 'pd_1',
      refreshToken: 'pdr_1',
      expiresAt: 1_000_000 + 3_600_000,
    })
    expect(mockKeystore.has('polythought-account-id-1')).toBe(true)
    expect(fake.log.at(-1)).toEqual({ method: 'GET', path: '/me', token: 'pd_1' })
  })

  it('pairs by code, with a key of its own for the account', async () => {
    const fake = fakeServer()
    let sent: unknown
    fake.on('POST /devices/pair', ({ body }) => {
      sent = body
      return json(issued)
    })

    const { account } = await signIn(
      server(),
      { kind: 'code', code: 'ABCDEFGHJKMN' },
      deps(fake.fetch),
    )

    expect(sent).toEqual({
      code: 'ABCDEFGHJKMN',
      name: 'Pixel 9',
      platform: 'android',
      signingKey: 'PUBLIC-KEY',
    })
    // Who signed in is not known when /me fails: the account goes by its server.
    expect(account.email).toBeUndefined()
  })

  it('deletes the key again when the server refuses', async () => {
    const fake = fakeServer()
    fake.on('POST /devices/pair', () => apiError(400, 'invalid_pairing_code'))

    await expect(
      signIn(server(), { kind: 'code', code: 'ABCDEFGHJKMN' }, deps(fake.fetch)),
    ).rejects.toMatchObject({ code: 'invalid_pairing_code' })
    expect(mockKeystore.size).toBe(0)
  })

  it('deletes the key again when the answer is not a sign-in', async () => {
    const fake = fakeServer()
    fake.on('POST /devices/pair', () => new Response('<html>Welcome to the Wi-Fi</html>'))

    await expect(
      signIn(server(), { kind: 'code', code: 'ABCDEFGHJKMN' }, deps(fake.fetch)),
    ).rejects.toMatchObject({ name: 'NetworkError' })
    expect(mockKeystore.size).toBe(0)
  })

  it('says a screen lock is needed when the keystore cannot make the key', async () => {
    const fake = fakeServer()
    const noLock = Object.assign(new Error('no lock'), { code: 'ERR_NO_SCREEN_LOCK' })

    await expect(
      signIn(
        server(),
        { kind: 'password', email: 'a@b.c', password: 'pw' },
        deps(fake.fetch, { createKey: async () => Promise.reject(noLock) }),
      ),
    ).rejects.toBeInstanceOf(NoScreenLockError)
    expect(fake.log).toEqual([])
  })
})
