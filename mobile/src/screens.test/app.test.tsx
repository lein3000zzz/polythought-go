// The whole app through its real router: what shows first, and what a link can reach.
import { act, fireEvent, waitFor } from '@testing-library/react-native'
import * as LocalAuthentication from 'expo-local-authentication'
import { renderRouter, screen, testRouter } from 'expo-router/testing-library'

import { confirmations, me, stats } from '@/test/fixtures'
import { mockKeystore, mockSecureValues } from '@/test/mocks'
import { freshTokens, testAccount } from '@/test/render'
import { fakeServer, json } from '@/test/server'

jest.unmock('expo-router')

const auth = jest.mocked(LocalAuthentication)
const realFetch = globalThis.fetch

function start() {
  const server = fakeServer()
  server.on('GET /me', () => json(me()))
  server.on('GET /workflows/stats', () => json(stats))
  server.on('GET /me/confirmations', () => json(confirmations(1)))
  server.on('DELETE /me/devices/:id', () => new Response(null, { status: 204 }))
  globalThis.fetch = server.fetch as typeof fetch
  return server
}

// As the phone kept it when the app was last open.
function keepAccount() {
  mockSecureValues.set('accounts.v1', JSON.stringify([testAccount]))
  mockSecureValues.set('accounts.active', testAccount.id)
  mockSecureValues.set(`account.${testAccount.id}.tokens`, JSON.stringify(freshTokens()))
  mockKeystore.add(testAccount.keyAlias)
}

const refuse = () =>
  auth.authenticateAsync.mockResolvedValue({ success: false, error: 'user_cancel' })
const accept = () => auth.authenticateAsync.mockResolvedValue({ success: true })

const press = async (name: string) => {
  const button = await screen.findByRole('button', { name })
  await act(async () => {
    fireEvent.press(button)
  })
}

afterEach(() => {
  globalThis.fetch = realFetch
  accept()
})

const open = (initialUrl = '/') => renderRouter('./src/app', { initialUrl })

describe('The app', () => {
  it('starts at adding an account, with no lock, when it has none', async () => {
    start()
    await open()
    expect(await screen.findByRole('button', { name: 'Scan the QR code' })).toBeOnTheScreen()
    expect(screen.queryByText('Polythought is locked')).toBeNull()
  })

  it('starts locked with an account, then opens at Home', async () => {
    start()
    keepAccount()
    refuse()
    await open()
    expect(await screen.findByText('Polythought is locked')).toBeOnTheScreen()
    expect(screen.queryByLabelText(/^Paper:/)).toBeNull()

    accept()
    await press('Unlock')
    expect(await screen.findByLabelText('Paper: up $12.40, 2 workflows')).toBeOnTheScreen()
  })

  it.each(['/workflow/w-spread', '/settings', '/accounts', '/add/sign-in', '/pair', '/held'])(
    'stays locked when a link opens %s',
    async (link) => {
      start()
      keepAccount()
      refuse()
      await open(link)
      expect(await screen.findByText('Polythought is locked')).toBeOnTheScreen()
      // The lock's button is the only one in reach.
      expect(screen.getAllByRole('button')).toHaveLength(1)

      await testRouter.navigate('/settings')
      expect(screen.getByText('Polythought is locked')).toBeOnTheScreen()
      expect(screen.getAllByRole('button')).toHaveLength(1)
    },
  )

  it.each(['/', '/settings', '/workflow/w-spread', '/held', '/accounts'])(
    'has no page of an account at %s with none signed in',
    async (link) => {
      const server = start()
      await open(link)
      expect(await screen.findByRole('button', { name: 'Scan the QR code' })).toBeOnTheScreen()
      expect(server.log).toEqual([])
    },
  )

  it('goes back to adding an account after the last one signs out', async () => {
    start()
    keepAccount()
    await open('/settings')
    await press('Sign out')
    await press('Sign out now')

    expect(await screen.findByRole('button', { name: 'Scan the QR code' })).toBeOnTheScreen()
    expect(mockSecureValues.has(`account.${testAccount.id}.tokens`)).toBe(false)
  })

  it('says so when the server signed the phone out', async () => {
    const server = start()
    server.on('GET /me', () => json({ error: { code: 'unauthenticated', message: 'x' } }, 401))
    server.on('POST /devices/refresh', () =>
      json({ error: { code: 'unauthenticated', message: 'x' } }, 401),
    )
    keepAccount()
    await open()

    expect(await screen.findByRole('button', { name: 'Sign in again' })).toBeOnTheScreen()
    await waitFor(() => expect(mockKeystore.size).toBe(0))
  })
})
