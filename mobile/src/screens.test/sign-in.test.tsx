import { onlineManager } from '@tanstack/react-query'
import { screen, userEvent, waitFor } from '@testing-library/react-native'

import { mockKeystore, mockParams, mockRouter, mockSecureValues } from '@/test/mocks'
import { freshTokens, newManager, press, renderSignedOut, testAccount } from '@/test/render'
import { apiError, fakeServer, json } from '@/test/server'

import SignInScreen from '@/app/add/sign-in'

const realFetch = globalThis.fetch

function signInServer(origin?: string) {
  const server = fakeServer(origin)
  const sent: unknown[] = []
  const issue = ({ body }: { body: unknown }) => {
    sent.push(body)
    return json({
      device: { id: 'dev-9', name: 'Pixel 9', platform: 'android' },
      accessToken: 'pd_9',
      refreshToken: 'pdr_9',
      tokenType: 'Bearer',
      expiresIn: 3600,
    })
  }
  server.on('POST /devices/login', issue)
  server.on('POST /devices/pair', issue)
  server.on('GET /me', () => json({ id: 'user-1', email: 'ada@example.com' }))
  // Signing in comes before there is an account: it goes through the app's own fetch.
  globalThis.fetch = server.fetch as typeof fetch
  return { ...server, sent }
}

afterEach(() => {
  globalThis.fetch = realFetch
  onlineManager.setOnline(true)
})

const type = async (label: string, text: string) =>
  userEvent.setup().type(await screen.findByLabelText(label), text)

describe('Sign in', () => {
  it('signs in by email and password, once the server is checked', async () => {
    const server = signInServer()
    mockParams.current = { server: server.origin }
    const { manager } = await renderSignedOut(<SignInScreen />)

    expect(await screen.findByText('Polythought 0.2.0')).toBeOnTheScreen()
    await type('Email', 'ada@example.com')
    await type('Password', 'correct horse')
    await press('Sign in')

    await waitFor(() => expect(mockRouter.replace).toHaveBeenCalledWith('/'))
    expect(server.sent).toEqual([
      expect.objectContaining({
        email: 'ada@example.com',
        password: 'correct horse',
        platform: 'android',
        signingKey: expect.stringMatching(/^MFkw/),
      }),
    ])
    expect(manager.getState().active).toMatchObject({ email: 'ada@example.com', deviceId: 'dev-9' })
    expect(mockKeystore.size).toBe(1)
    // The password is kept nowhere.
    expect(JSON.stringify([...mockSecureValues])).not.toContain('correct horse')
  })

  it('has the code from a QR code ready, and sends it only when asked', async () => {
    const server = signInServer()
    mockParams.current = { server: server.origin, code: 'ABCDEFGHJKMN' }
    await renderSignedOut(<SignInScreen />)

    expect(await screen.findByText('Polythought 0.2.0')).toBeOnTheScreen()
    expect(screen.getByPlaceholderText('ABCD-EFGH-JKMN')).toHaveDisplayValue('ABCD-EFGH-JKMN')
    expect(server.sent).toEqual([])

    await press('Sign in')
    await waitFor(() => expect(mockRouter.replace).toHaveBeenCalledWith('/'))
    expect(server.sent).toEqual([expect.objectContaining({ code: 'ABCDEFGHJKMN' })])
  })

  it('refuses a server at another level of the API', async () => {
    const server = signInServer()
    server.on('GET /version', () => json({ version: '9.0.0', compatibility: 2 }))
    mockParams.current = { server: server.origin, code: 'ABCDEFGHJKMN' }
    await renderSignedOut(<SignInScreen />)

    expect(await screen.findByText(/newer than this app works with/)).toBeOnTheScreen()
    expect(screen.getByRole('button', { name: 'Sign in' })).toBeDisabled()

    // Changed meanwhile, it is checked again.
    server.on('GET /version', () => json({ version: '0.2.0', compatibility: 1 }))
    await press('Check again')
    expect(await screen.findByText('Polythought 0.2.0')).toBeOnTheScreen()
  })

  it('sends nothing to a server it has not checked, not even from the keyboard', async () => {
    const server = signInServer()
    server.on('GET /version', () => json({ version: '9.0.0', compatibility: 2 }))
    mockParams.current = { server: server.origin }
    await renderSignedOut(<SignInScreen />)
    await screen.findByText(/newer than this app works with/)

    await type('Email', 'ada@example.com')
    await userEvent
      .setup()
      .type(screen.getByLabelText('Password'), 'correct horse', { submitEditing: true })

    expect(server.sent).toEqual([])
    expect(mockKeystore.size).toBe(0)
  })

  it('warns of plain http to a private address', async () => {
    const server = signInServer('http://192.168.1.20:3000')
    mockParams.current = { server: server.origin }
    await renderSignedOut(<SignInScreen />)
    expect(screen.getByText(/reached over plain http/)).toBeOnTheScreen()
    expect(await screen.findByText('Polythought 0.2.0')).toBeOnTheScreen()
  })

  it('says what went wrong, and leaves no key behind', async () => {
    const server = signInServer()
    server.on('POST /devices/login', () =>
      apiError(401, 'invalid_credentials', 'wrong email or password'),
    )
    mockParams.current = { server: server.origin }
    await renderSignedOut(<SignInScreen />)

    await screen.findByText('Polythought 0.2.0')
    await type('Email', 'ada@example.com')
    await type('Password', 'nope')
    await press('Sign in')

    expect(await screen.findByText('Wrong email or password')).toBeOnTheScreen()
    expect(mockKeystore.size).toBe(0)
    expect(mockRouter.replace).not.toHaveBeenCalled()
  })

  it('is off while offline', async () => {
    const server = signInServer()
    onlineManager.setOnline(false)
    mockParams.current = { server: server.origin, code: 'ABCDEFGHJKMN' }
    await renderSignedOut(<SignInScreen />)

    expect(await screen.findByText('Polythought 0.2.0')).toBeOnTheScreen()
    expect(screen.getByText('You are offline. Connect to sign in.')).toBeOnTheScreen()
    expect(screen.getByRole('button', { name: 'Sign in' })).toBeDisabled()
  })

  it('refuses a server address from a link that it would not take typed', async () => {
    mockParams.current = { server: 'http://evil.example.com', code: 'ABCDEFGHJKMN' }
    await renderSignedOut(<SignInScreen />)
    expect(screen.getByText(/^Use https\./)).toBeOnTheScreen()
    expect(screen.queryByRole('button', { name: 'Sign in' })).toBeNull()
  })

  it.each([
    ['takes the place of the signed-out account it is for', true, ['dev-9']],
    ['never removes an account still signed in, whatever a link says', false, ['dev-1', 'dev-9']],
  ])('%s', async (_, signedOut, devices) => {
    const server = signInServer()
    // Someone else's, still signed in.
    server.on('GET /me', ({ headers }) =>
      headers.get('Authorization') === 'Bearer pd_1'
        ? json({ id: 'user-2', email: 'grace@example.com' })
        : json({ id: 'user-1', email: 'ada@example.com' }),
    )
    const manager = newManager(server.fetch)
    await manager.add({ ...testAccount, userId: undefined }, freshTokens())
    if (signedOut) await manager.markSignedOut(testAccount.id, 'revoked')
    mockParams.current = { server: server.origin, code: 'ABCDEFGHJKMN', replaces: testAccount.id }
    await renderSignedOut(<SignInScreen />, manager)

    await screen.findByText('Polythought 0.2.0')
    await press('Sign in')
    await waitFor(() => expect(mockRouter.replace).toHaveBeenCalledWith('/'))

    expect(manager.getState().accounts.map((a) => a.deviceId)).toEqual(devices)
    expect(manager.getState().active?.deviceId).toBe('dev-9')
  })
})
