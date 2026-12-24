import * as SecureStore from 'expo-secure-store'

import { mockKeystore, mockSecureValues } from '@/test/mocks'
import { apiError, fakeServer, json } from '@/test/server'

import { AccountManager, NotStoredError, RevokeFailedError } from './manager'
import { accountStore, type Account } from './store'

const tokens = (n: number) => ({
  accessToken: `pd_${n}`,
  refreshToken: `pdr_${n}`,
  expiresAt: Date.now() + 3_600_000,
})

function account(id: string, server: string, more: Partial<Account> = {}): Account {
  return {
    id,
    server,
    host: new URL(server).host,
    insecure: false,
    email: `${id}@example.com`,
    userId: `user-${id}`,
    deviceId: `device-${id}`,
    deviceName: 'Pixel 9',
    keyAlias: `polythought-account-${id}`,
    addedAt: '2026-12-12T10:00:00Z',
    ...more,
  }
}

function setup(fetch = fakeServer().fetch) {
  const dropped: string[] = []
  const manager = new AccountManager({
    store: accountStore,
    deleteKey: async (alias) => {
      mockKeystore.delete(alias)
    },
    dropCache: async (id) => {
      dropped.push(id)
    },
    fetch,
  })
  return { manager, dropped }
}

describe('AccountManager', () => {
  it('keeps accounts across servers in SecureStore, and switches between them', async () => {
    const { manager } = setup()
    await manager.load()
    expect(manager.getState()).toMatchObject({ loaded: true, accounts: [], active: undefined })

    const a = account('a', 'https://one.example.com')
    const b = account('b', 'http://192.168.1.20:3000', { insecure: true })
    await manager.add(a, tokens(1))
    await manager.add(b, tokens(2))

    // The one added last is in use.
    expect(manager.getState().active?.id).toBe('b')
    expect(manager.getState().accounts.map((x) => x.id)).toEqual(['a', 'b'])

    await manager.switchTo('a')
    expect(manager.getState().active?.id).toBe('a')

    // Everything is in SecureStore: the list, the one in use, and each account's tokens.
    expect([...mockSecureValues.keys()].sort()).toEqual([
      'account.a.tokens',
      'account.b.tokens',
      'accounts.active',
      'accounts.v1',
    ])
    expect(JSON.parse(mockSecureValues.get('account.b.tokens')!)).toMatchObject({
      refreshToken: 'pdr_2',
    })
    expect(SecureStore.setItemAsync).toHaveBeenCalled()

    // As the app starts again.
    const again = setup().manager
    await again.load()
    expect(again.getState().active?.id).toBe('a')
    expect(again.getState().accounts).toEqual([a, b])
  })

  it('ignores a switch to an account it does not have', async () => {
    const { manager } = setup()
    await manager.add(account('a', 'https://one.example.com'), tokens(1))

    await manager.switchTo('nope')

    expect(manager.getState().active?.id).toBe('a')
  })

  it('signs out by revoking the phone on the server, then forgets the account', async () => {
    const server = fakeServer('https://one.example.com')
    server.on('DELETE /me/devices/:id', () => new Response(null, { status: 204 }))
    const { manager, dropped } = setup(server.fetch)

    const a = account('a', server.origin)
    const b = account('b', 'https://two.example.com')
    mockKeystore.add(a.keyAlias)
    mockKeystore.add(b.keyAlias)
    await manager.add(b, tokens(2))
    await manager.add(a, tokens(1))

    await manager.signOut('a')

    expect(server.log).toEqual([{ method: 'DELETE', path: '/me/devices/device-a', token: 'pd_1' }])
    expect(mockKeystore.has(a.keyAlias)).toBe(false)
    expect(mockKeystore.has(b.keyAlias)).toBe(true)
    expect(mockSecureValues.has('account.a.tokens')).toBe(false)
    expect(dropped).toEqual(['a'])
    // The other account is in use now.
    expect(manager.getState().accounts.map((x) => x.id)).toEqual(['b'])
    expect(manager.getState().active?.id).toBe('b')
  })

  it('says when the server cannot be reached to sign out, and forgets the account if asked', async () => {
    const offline = fakeServer('https://one.example.com')
    const { manager } = setup(async () => {
      throw new TypeError('Network request failed')
    })
    const a = account('a', offline.origin)
    mockKeystore.add(a.keyAlias)
    await manager.add(a, tokens(1))

    await expect(manager.signOut('a')).rejects.toBeInstanceOf(RevokeFailedError)
    expect(manager.getState().accounts).toHaveLength(1)
    expect(mockKeystore.has(a.keyAlias)).toBe(true)

    await manager.signOut('a', { force: true })
    expect(manager.getState()).toMatchObject({ accounts: [], active: undefined })
    expect(mockKeystore.has(a.keyAlias)).toBe(false)
    expect(mockSecureValues.get('accounts.active')).toBeUndefined()
  })

  it('takes a phone already signed out on the server as signed out', async () => {
    const server = fakeServer('https://one.example.com')
    server.on('DELETE /me/devices/:id', () => apiError(401, 'unauthenticated'))
    server.on('POST /devices/refresh', () => apiError(401, 'unauthenticated'))
    const { manager } = setup(server.fetch)
    await manager.add(account('a', server.origin), tokens(1))

    await manager.signOut('a')

    expect(manager.getState().accounts).toEqual([])
  })

  it('marks an account signed out on this phone when the server stops taking its tokens', async () => {
    const server = fakeServer('https://one.example.com')
    server.on('GET /me', () => apiError(401, 'unauthenticated'))
    server.on('POST /devices/refresh', () =>
      apiError(
        401,
        'unauthenticated',
        'the refresh token was used already, so the phone was signed out',
      ),
    )
    const { manager, dropped } = setup(server.fetch)
    const a = account('a', server.origin)
    mockKeystore.add(a.keyAlias)
    await manager.add(a, tokens(1))

    const session = manager.session(manager.getState().active!)
    await expect(session.request(`${server.origin}/api/v1/me`)).rejects.toMatchObject({
      reason: 'copied',
    })
    await manager.load()

    const marked = manager.getState().active
    expect(marked?.signedOut?.reason).toBe('copied')
    expect(mockSecureValues.has('account.a.tokens')).toBe(false)
    expect(mockKeystore.has(a.keyAlias)).toBe(false)
    expect(dropped).toEqual(['a'])

    // Signed out, it is forgotten with nothing sent.
    const sent = server.log.length
    await manager.signOut('a')
    expect(server.log).toHaveLength(sent)
    expect(manager.getState().accounts).toEqual([])
  })

  it('replaces an account of the same user on the same server', async () => {
    const server = fakeServer('https://one.example.com')
    server.on('DELETE /me/devices/:id', () => new Response(null, { status: 204 }))
    server.on('GET /me', () => json({ id: 'x' }))
    const { manager } = setup(server.fetch)

    await manager.add(account('old', server.origin, { userId: 'u1' }), tokens(1))
    await manager.add(account('new', server.origin, { userId: 'u1' }), tokens(2))

    expect(manager.getState().accounts.map((x) => x.id)).toEqual(['new'])
    expect(server.log).toEqual([
      { method: 'DELETE', path: '/me/devices/device-old', token: 'pd_1' },
    ])
  })

  it('never stores tokens of an account forgotten while they were on their way', async () => {
    const server = fakeServer('https://one.example.com')
    let answer = () => {}
    let sent = () => {}
    const asked = new Promise<void>((r) => {
      sent = r
    })
    server.on('GET /version', () => json({ version: '0.2.0', compatibility: 1 }))
    server.on('POST /devices/refresh', async () => {
      await new Promise<void>((r) => {
        answer = r
        sent()
      })
      return json({ accessToken: 'pd_2', refreshToken: 'pdr_2', expiresIn: 3600 })
    })
    const { manager } = setup(server.fetch)
    await manager.add(account('a', server.origin), tokens(1))
    const session = manager.session(manager.getState().active!)
    const refreshing = session.refresh().catch(() => undefined)
    await asked

    await manager.markSignedOut('a', 'revoked')
    answer()
    await refreshing

    expect(mockSecureValues.has('account.a.tokens')).toBe(false)
    await expect(session.request(`${server.origin}/api/v1/me`)).rejects.toMatchObject({
      name: 'SignedOutError',
    })
  })

  it('forgets an account within seconds when forced, though the server says nothing', async () => {
    const { manager } = setup(() => new Promise(() => undefined))
    await manager.add(account('a', 'https://one.example.com'), tokens(1))

    jest.useFakeTimers()
    try {
      const out = manager.signOut('a', { force: true })
      await jest.advanceTimersByTimeAsync(5000)
      await out
      expect(manager.getState().accounts).toEqual([])
      expect(mockSecureValues.has('account.a.tokens')).toBe(false)
    } finally {
      jest.useRealTimers()
    }
  })

  it.each(['account.b.tokens', 'accounts.v1', 'accounts.active'])(
    'undoes a sign-in it cannot store at %s, on the server too',
    async (broken) => {
      const server = fakeServer('https://one.example.com')
      server.on('DELETE /me/devices/:id', () => new Response(null, { status: 204 }))
      const { manager } = setup(server.fetch)
      const a = account('a', server.origin)
      const b = account('b', server.origin)
      mockKeystore.add(a.keyAlias).add(b.keyAlias)
      await manager.add(a, tokens(1))

      let failed = false
      const set = jest.mocked(SecureStore.setItemAsync)
      const really = set.getMockImplementation()!
      set.mockImplementation(async (key, value) => {
        if (key === broken && !failed) {
          failed = true
          throw new Error('no space')
        }
        return really(key, value)
      })
      try {
        await expect(manager.add(b, tokens(2))).rejects.toBeInstanceOf(NotStoredError)
      } finally {
        set.mockImplementation(really)
      }

      expect(server.log).toEqual([
        { method: 'DELETE', path: '/me/devices/device-b', token: 'pd_2' },
      ])
      expect([...mockKeystore]).toEqual([a.keyAlias])
      expect(mockSecureValues.has('account.b.tokens')).toBe(false)
      expect(manager.getState().active?.id).toBe('a')

      // As the app starts again.
      const again = setup().manager
      await again.load()
      expect(again.getState().accounts.map((x) => x.id)).toEqual(['a'])
      expect(again.getState().active?.id).toBe('a')
    },
  )

  it('names an account once its server says who it is, and keeps the name', async () => {
    const { manager } = setup()
    const nameless = { email: undefined, userId: undefined }
    await manager.add(account('a', 'https://one.example.com', nameless), tokens(1))

    await manager.identify('a', { id: 'u1', email: 'ada@example.com' })

    expect(manager.getState().active).toMatchObject({ userId: 'u1', email: 'ada@example.com' })
    const again = setup().manager
    await again.load()
    expect(again.getState().active?.email).toBe('ada@example.com')
  })

  it('replaces a nameless account of the same user when signing in again', async () => {
    const server = fakeServer('https://one.example.com')
    server.on('GET /me', () => json({ id: 'u1', email: 'ada@example.com' }))
    server.on('DELETE /me/devices/:id', () => new Response(null, { status: 204 }))
    const { manager } = setup(server.fetch)

    const nameless = { email: undefined, userId: undefined }
    await manager.add(account('old', server.origin, nameless), tokens(1))
    await manager.add(account('new', server.origin, { userId: 'u1' }), tokens(2))

    expect(manager.getState().accounts.map((x) => x.id)).toEqual(['new'])
    expect(manager.getState().active?.id).toBe('new')
    expect(server.log.at(-1)).toEqual({
      method: 'DELETE',
      path: '/me/devices/device-old',
      token: 'pd_1',
    })
  })

  it.each([
    ['the new one in use', undefined],
    ['the user back at the old one', 'old'],
  ])(
    'keeps one account when the old one hears who it is as it is signed out, %s',
    async (_, to) => {
      const server = fakeServer('https://one.example.com')
      let answer = () => {}
      let sent = () => {}
      const asked = new Promise<void>((r) => {
        sent = r
      })
      server.on('DELETE /me/devices/:id', async () => {
        sent()
        await new Promise<void>((r) => {
          answer = r
        })
        return new Response(null, { status: 204 })
      })
      const { manager } = setup(server.fetch)
      await manager.add(account('old', server.origin, { userId: 'u1' }), tokens(1))

      const adding = manager.add(account('new', server.origin, { userId: 'u1' }), tokens(2))
      await asked
      if (to) await manager.switchTo(to)
      const heard = manager.identify('old', { id: 'u1', email: 'old@example.com' })
      answer()
      await Promise.all([adding, heard])

      expect(manager.getState().accounts.map((x) => x.id)).toEqual(['new'])
      expect(manager.getState().active?.id).toBe('new')
      expect(mockSecureValues.has('account.new.tokens')).toBe(true)
      // Only the old one was signed out on the server.
      expect(server.log.map((l) => l.path)).toEqual(['/me/devices/device-old'])
    },
  )

  it('keeps the new account when the old one hears who it is before it is signed out', async () => {
    const server = fakeServer('https://one.example.com')
    let answer = () => {}
    let sent = () => {}
    const asked = new Promise<void>((r) => {
      sent = r
    })
    server.on('GET /me', async () => {
      sent()
      await new Promise<void>((r) => {
        answer = r
      })
      return json({ id: 'u1', email: 'ada@example.com' })
    })
    server.on('DELETE /me/devices/:id', () => new Response(null, { status: 204 }))
    const { manager } = setup(server.fetch)
    const nameless = { email: undefined, userId: undefined }
    await manager.add(account('old', server.origin, nameless), tokens(1))

    // The new one asks who the old one is, as a page of the old one gets its own answer.
    const adding = manager.add(account('new', server.origin, { userId: 'u1' }), tokens(2))
    await asked
    await manager.identify('old', { id: 'u1', email: 'ada@example.com' })
    expect(manager.getState().accounts.map((x) => x.id)).toEqual(['old', 'new'])
    answer()
    await adding

    expect(manager.getState().accounts.map((x) => x.id)).toEqual(['new'])
    expect(server.log.filter((l) => l.method === 'DELETE').map((l) => l.path)).toEqual([
      '/me/devices/device-old',
    ])
  })

  it('keeps when a refresh token was sent, over a restart of the app', async () => {
    const sent = { ...tokens(1), refreshSent: { at: 5000, boot: 7 } }
    await accountStore.saveTokens('a', sent)
    await expect(accountStore.tokens('a')).resolves.toEqual(sent)

    // An older version of the app kept no time.
    await accountStore.saveTokens('a', { ...tokens(1), refreshSent: true })
    await expect(accountStore.tokens('a')).resolves.toMatchObject({ refreshSent: true })

    mockSecureValues.set('account.a.tokens', JSON.stringify({ ...tokens(1), refreshSent: {} }))
    await expect(accountStore.tokens('a')).resolves.toBeNull()
  })

  it('does not take storage it cannot read for a phone with no accounts', async () => {
    const { manager } = setup()
    await manager.add(account('a', 'https://one.example.com'), tokens(1))

    const again = setup().manager
    jest.mocked(SecureStore.getItemAsync).mockRejectedValueOnce(new Error('keystore busy'))
    await again.load()
    expect(again.getState()).toMatchObject({ loaded: false, failed: true })

    await again.load()
    expect(again.getState()).toMatchObject({ loaded: true, failed: false })
    expect(again.getState().active?.id).toBe('a')
  })
})
