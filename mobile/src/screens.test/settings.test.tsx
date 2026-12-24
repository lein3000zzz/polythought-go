import { screen, waitFor } from '@testing-library/react-native'
import Constants from 'expo-constants'

import { mockKeystore, mockRouter, mockSecureValues } from '@/test/mocks'
import { press, renderSignedIn } from '@/test/render'
import { fakeServer } from '@/test/server'

import SettingsScreen from '@/app/(main)/settings'

// The app's config, as a build embeds it.
jest.mock('expo-constants', () => ({
  __esModule: true,
  default: { expoConfig: { version: '1.2.3-beta.4', extra: { signedWith: 'debug key' } } },
}))

describe('Settings', () => {
  it('shows the account, and the versions of the app and the server', async () => {
    await renderSignedIn(<SettingsScreen />, fakeServer())

    expect(screen.getByText('ada@example.com at polythought.example.com')).toBeOnTheScreen()
    expect(screen.getByText('This phone is Pixel 9 on the server.')).toBeOnTheScreen()
    expect(await screen.findByText('0.2.0')).toBeOnTheScreen()
    expect(screen.getByText('1.2.3-beta.4, signed with a debug key')).toBeOnTheScreen()
  })

  it('says only the version of a release', async () => {
    const config = Constants.expoConfig as { extra: object }
    const { extra } = config
    config.extra = {}
    try {
      await renderSignedIn(<SettingsScreen />, fakeServer())
      expect(screen.getByText('1.2.3-beta.4')).toBeOnTheScreen()
      expect(screen.queryByText(/debug key/)).toBeNull()
    } finally {
      config.extra = extra
    }
  })

  it('keeps the time before the app locks, 5 minutes until chosen', async () => {
    await renderSignedIn(<SettingsScreen />, fakeServer())

    expect(screen.getByRole('radio', { name: 'After 5 minutes' })).toBeChecked()
    await press('Immediately', 'radio')
    expect(screen.getByRole('radio', { name: 'Immediately' })).toBeChecked()
    expect(mockSecureValues.get('lock.after')).toBe('0')
  })

  it('signs out on the server and on the phone, after asking', async () => {
    const server = fakeServer()
    server.on('DELETE /me/devices/dev-1', () => new Response(null, { status: 204 }))
    const { manager } = await renderSignedIn(<SettingsScreen />, server)

    await press('Sign out')
    expect(server.log.some((l) => l.method === 'DELETE')).toBe(false)
    await press('Sign out now')

    await waitFor(() => expect(manager.getState().accounts).toEqual([]))
    expect(mockKeystore.size).toBe(0)
    expect(mockSecureValues.has('account.acc-1.tokens')).toBe(false)
    await waitFor(() => expect(mockRouter.replace).toHaveBeenCalledWith('/'))
  })

  it('asks again before it forgets an account the server was not told of', async () => {
    const server = fakeServer()
    server.on('DELETE /me/devices/dev-1', () => new Response(null, { status: 503 }))
    const { manager } = await renderSignedIn(<SettingsScreen />, server)

    await press('Sign out')
    await press('Sign out now')
    expect(await screen.findByText('Could not reach the server')).toBeOnTheScreen()
    expect(
      screen.getByText(/signed in to ada@example\.com at polythought\.example\.com until/),
    ).toBeOnTheScreen()
    expect(manager.getState().accounts).toHaveLength(1)

    await press('Remove')
    await waitFor(() => expect(manager.getState().accounts).toEqual([]))
  })
})
