import { onlineManager } from '@tanstack/react-query'
import { act, screen, waitFor } from '@testing-library/react-native'

import { keys } from '@/api/keys'
import { confirmations, me, stats } from '@/test/fixtures'
import { mockRouter } from '@/test/mocks'
import { keptCache, memoryPersister, press, renderSignedIn, testAccount } from '@/test/render'
import { fakeServer, json } from '@/test/server'

import HomeScreen from '@/app/(main)/index'

function homeServer({ stopped = false } = {}) {
  const server = fakeServer()
  let killSwitch = stopped
  server.on('GET /me', () => json(me(killSwitch)))
  server.on('GET /workflows/stats', () => json(stats))
  server.on('GET /me/confirmations', () => json(confirmations(2)))
  server.on('GET /version', () => json({ version: '0.2.0', compatibility: 1 }))
  server.on('PUT /me/kill-switch', ({ body }) => {
    killSwitch = (body as { on: boolean }).on
    return json({ on: killSwitch, since: '2026-12-12T10:00:00Z', cancelled: 2, left: 0 })
  })
  return server
}

afterEach(() => onlineManager.setOnline(true))

describe('Home', () => {
  it('shows the profit on paper and live, and what waits', async () => {
    await renderSignedIn(<HomeScreen />, homeServer())

    expect(await screen.findByLabelText('Paper: up $12.40, 2 workflows')).toBeOnTheScreen()
    expect(screen.getByLabelText('Live: down $3.20, 1 workflow')).toBeOnTheScreen()
    expect(screen.getByText('+$12.40')).toBeOnTheScreen()
    expect(screen.getByText('−$3.20')).toBeOnTheScreen()

    expect(await screen.findByRole('button', { name: 'Held actions: 2' })).toBeOnTheScreen()
    const failed = screen.getByRole('button', { name: 'Failed runs in the last 24 hours: 3' })

    expect(failed).toBeOnTheScreen()
    await press('Failed runs in the last 24 hours: 3')
    expect(mockRouter.push).toHaveBeenCalledWith('/failures')
  })

  it('turns the kill switch on, after asking, with no signature', async () => {
    const server = homeServer()
    await renderSignedIn(<HomeScreen />, server)

    await press('Turn the kill switch on')
    expect(server.log.some((l) => l.method === 'PUT')).toBe(false)
    await press('Turn on')

    expect(await screen.findByText(/^On since/)).toBeOnTheScreen()
    expect(screen.getByText(/2 resting orders cancelled/)).toBeOnTheScreen()
    const put = server.log.find((l) => l.method === 'PUT')
    expect(put).toEqual({ method: 'PUT', path: '/me/kill-switch', token: 'pd_1' })
  })

  it('forgets how many orders it cancelled once it was turned on anew', async () => {
    const server = homeServer()
    await renderSignedIn(<HomeScreen />, server)
    await press('Turn the kill switch on')
    await press('Turn on')
    expect(await screen.findByText(/2 resting orders cancelled/)).toBeOnTheScreen()

    // Off and on again in a browser, while the app heard nothing.
    server.on('GET /me', () => json({ ...me(true), liveStoppedAt: '2026-12-13T09:00:00Z' }))
    await act(async () => {
      await screen.getByTestId('page').props.refreshControl?.props.onRefresh()
    })
    await waitFor(() => expect(screen.queryByText(/orders cancelled/)).toBeNull())
    expect(screen.getByText(/^On since/)).toBeOnTheScreen()
  })

  it('gives an account its name from who the server says it is', async () => {
    const account = { ...testAccount, email: undefined, userId: undefined }
    const { manager } = await renderSignedIn(<HomeScreen />, homeServer(), { account })
    await waitFor(() => expect(manager.getState().active?.email).toBe('ada@example.com'))
  })

  it('leaves the kill switch as it is when the user cancels', async () => {
    const server = homeServer()
    await renderSignedIn(<HomeScreen />, server)

    await press('Turn the kill switch on')
    await press('Cancel')

    expect(screen.queryByText('Turn the kill switch on?')).toBeNull()
    expect(server.log.some((l) => l.method === 'PUT')).toBe(false)
  })

  it('says turning it off is for a browser', async () => {
    await renderSignedIn(<HomeScreen />, homeServer({ stopped: true }))

    expect(
      await screen.findByText('Your workflows place no live orders. Turn it off in a browser.'),
    ).toBeOnTheScreen()
    expect(screen.queryByRole('button', { name: 'Turn the kill switch on' })).toBeNull()
  })

  it('shows the last data offline, as of when it was fetched, with actions off', async () => {
    const at = Date.now() - 3 * 60 * 60_000
    const persister = memoryPersister(
      keptCache(at, [
        [keys.me, me(false)],
        [keys.stats, stats],
      ]),
    )
    onlineManager.setOnline(false)
    const server = homeServer()

    await renderSignedIn(<HomeScreen />, server, { persister })

    expect(await screen.findByText(/^You are offline\. Showing data as of /)).toBeOnTheScreen()
    expect(screen.getByLabelText('Paper: up $12.40, 2 workflows')).toBeOnTheScreen()
    expect(screen.getByRole('button', { name: 'Turn the kill switch on' })).toBeDisabled()
    // Nothing was asked of the server.
    await waitFor(() => expect(server.log.filter((l) => l.path !== '/version')).toEqual([]))
  })
})
