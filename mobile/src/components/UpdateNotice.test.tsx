import { screen, waitFor } from '@testing-library/react-native'
import Constants from 'expo-constants'
import { Linking } from 'react-native'

import { mockSecureValues } from '@/test/mocks'
import { press, renderSignedIn } from '@/test/render'
import { fakeServer, json } from '@/test/server'

import { UpdateNotice } from './UpdateNotice'

jest.mock('expo-constants', () => ({
  __esModule: true,
  default: { expoConfig: { version: '0.0.7' } },
}))
const app = Constants.expoConfig as { version: string }
afterEach(() => {
  app.version = '0.0.7'
})

function serverAt(version: string) {
  const server = fakeServer()
  server.on('GET /version', () => json({ version, compatibility: 1 }))
  return server
}

const asked = (server: ReturnType<typeof fakeServer>) =>
  waitFor(() => expect(server.log.some((l) => l.path === '/version')).toBe(true))

describe('The update notice', () => {
  it('leads to the newer version, asking only the account’s own server', async () => {
    const open = jest.spyOn(Linking, 'openURL').mockResolvedValue(undefined)
    // The fake server refuses any other address.
    const server = serverAt('0.0.8')
    await renderSignedIn(<UpdateNotice />, server)

    await press('Get version 0.0.8')
    expect(open).toHaveBeenCalledWith(
      'https://github.com/lein3000zzz/polythought-go/releases/tag/v0.0.8',
    )
    expect(server.log.map((l) => l.path)).toEqual(['/version'])
    // At Settings it stays.
    expect(screen.queryByRole('button', { name: 'Not now' })).toBeNull()
  })

  it.each([
    ['the same version', '0.0.7', '0.0.7'],
    ['an older server', '0.0.6', '0.0.7'],
    ['a development server', 'dev', '0.0.7'],
    ['a development app', '0.0.8', '0.0.0-dev'],
  ])('shows nothing for %s', async (_, at, version) => {
    app.version = version
    const server = serverAt(at)
    await renderSignedIn(<UpdateNotice />, server)
    await asked(server)
    expect(screen.queryByText(/of the app is out/)).toBeNull()
  })

  it('stays away once put away, until there is a newer one still', async () => {
    const first = await renderSignedIn(<UpdateNotice dismissible />, serverAt('0.0.8'))
    await press('Not now')
    expect(screen.queryByText(/of the app is out/)).toBeNull()
    expect(mockSecureValues.get('update.dismissed')).toBe('0.0.8')
    await first.unmount()

    const same = serverAt('0.0.8')
    const second = await renderSignedIn(<UpdateNotice dismissible />, same)
    await asked(same)
    expect(screen.queryByText(/of the app is out/)).toBeNull()
    await second.unmount()

    await renderSignedIn(<UpdateNotice dismissible />, serverAt('0.0.9'))
    expect(await screen.findByText(/^Version 0\.0\.9 of the app is out/)).toBeOnTheScreen()
  })
})
