import { onlineManager } from '@tanstack/react-query'
import { act, fireEvent, screen, waitFor } from '@testing-library/react-native'

import { keys } from '@/api/keys'
import { phoneZone } from '@/lib/zone'
import { confirmations, me, stats } from '@/test/fixtures'
import { mockRouter } from '@/test/mocks'
import { keptCache, memoryPersister, press, renderSignedIn, testAccount } from '@/test/render'
import { apiError, fakeServer, json } from '@/test/server'

import HomeScreen from '@/app/(main)/index'

jest.mock('@/lib/zone', () => {
  const real = jest.requireActual<typeof import('@/lib/zone')>('@/lib/zone')
  return { phoneZone: jest.fn(real.phoneZone) }
})
beforeEach(() => jest.mocked(phoneZone).mockReturnValue(stats.timeZone))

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

    expect(
      await screen.findByLabelText(
        'Paper: up $1.50 today. Since the start: up $12.40, 2 workflows',
      ),
    ).toBeOnTheScreen()
    expect(
      screen.getByLabelText('Live: down $0.70 today. Since the start: down $3.20, 1 workflow'),
    ).toBeOnTheScreen()
    expect(screen.getByText('+$1.50')).toBeOnTheScreen()
    expect(screen.getByText('+$12.40')).toBeOnTheScreen()
    expect(screen.getByText('−$3.20')).toBeOnTheScreen()

    expect(await screen.findByRole('button', { name: 'Held actions: 2' })).toBeOnTheScreen()
    const failed = screen.getByRole('button', { name: 'Failed runs in the last 24 hours: 3' })

    expect(failed).toBeOnTheScreen()
    await press('Failed runs in the last 24 hours: 3')
    expect(mockRouter.push).toHaveBeenCalledWith('/failures')
  })

  it('asks for the phone’s own day', async () => {
    const server = homeServer()
    const asked: (string | null)[] = []
    server.on('GET /workflows/stats', ({ query }) => {
      asked.push(query.get('tz'))
      return json({ ...stats, timeZone: 'Asia/Tokyo' })
    })
    jest.mocked(phoneZone).mockReturnValue('Asia/Tokyo')
    await renderSignedIn(<HomeScreen />, server)

    expect(await screen.findByText('+$1.50')).toBeOnTheScreen()
    expect(new Set(asked)).toEqual(new Set(['Asia/Tokyo']))
    expect(screen.queryByText(/midnight/)).toBeNull()
  })

  it('counts from midnight UTC, and says so, when the server does not know the zone', async () => {
    const server = homeServer()
    server.on('GET /workflows/stats', ({ query }) =>
      query.has('tz')
        ? apiError(400, 'invalid_input', 'no such time zone')
        : json({ ...stats, timeZone: 'UTC' }),
    )
    jest.mocked(phoneZone).mockReturnValue('Europe/Nowhere')
    await renderSignedIn(<HomeScreen />, server)

    expect(await screen.findByText(/Today counts from midnight in UTC\./)).toBeOnTheScreen()
  })

  it('says in words that today is not known, never 0', async () => {
    const server = homeServer()
    const live = { ...stats.live, today: { known: false, unknown: 1 } }
    server.on('GET /workflows/stats', () => json({ ...stats, live }))
    await renderSignedIn(<HomeScreen />, server)

    expect(
      await screen.findByLabelText(
        'Live: today not known. For 1 workflow. Since the start: down $3.20, 1 workflow',
      ),
    ).toBeOnTheScreen()
    expect(screen.getByText('Not known')).toBeOnTheScreen()
    expect(screen.queryByText('$0.00')).toBeNull()
    // Paper's is, and stays apart.
    expect(screen.getByText('+$1.50')).toBeOnTheScreen()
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

  it.each([
    ['no answer', () => Promise.reject(new TypeError('Network request failed'))],
    ['a proxy’s answer', () => new Response('<html>Gateway timeout</html>', { status: 504 })],
  ])('says orders may still be being cancelled after %s, and asks how it is', async (_, answer) => {
    const server = homeServer()
    server.on('PUT /me/kill-switch', answer)
    await renderSignedIn(<HomeScreen />, server)
    await press('Turn the kill switch on')
    // The server took it, and goes on.
    server.on('GET /me', () => json(me(true)))
    await press('Turn on')

    expect(
      await screen.findByText(/may be on, and the server may still be cancelling orders/),
    ).toBeOnTheScreen()
    expect(await screen.findByText(/^On since/)).toBeOnTheScreen()
    expect(screen.queryByText(/Could not reach|orders? cancelled/)).toBeNull()
  })

  it('gives the server two minutes to cancel orders', async () => {
    const server = homeServer()
    await renderSignedIn(<HomeScreen />, server)
    await press('Turn the kill switch on')
    let asked = false
    server.on('PUT /me/kill-switch', () => {
      asked = true
      return new Promise<Response>(() => undefined)
    })
    const button = screen.getByRole('button', { name: 'Turn on' })
    jest.useFakeTimers()
    try {
      await fireEvent.press(button)
      await act(() => jest.advanceTimersByTimeAsync(119_000))
      expect(asked).toBe(true)
      expect(screen.queryByText(/The server has not answered/)).toBeNull()
      await act(() => jest.advanceTimersByTimeAsync(2000))
      expect(screen.getByText(/The server has not answered/)).toBeOnTheScreen()
    } finally {
      // What it left due goes off now, on the timers it was set on.
      await screen.unmount()
      await jest.runOnlyPendingTimersAsync()
      jest.useRealTimers()
    }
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
    expect(
      screen.getByLabelText('Paper: up $1.50 today. Since the start: up $12.40, 2 workflows'),
    ).toBeOnTheScreen()
    expect(screen.getByRole('button', { name: 'Turn the kill switch on' })).toBeDisabled()
    // Nothing was asked of the server.
    await waitFor(() => expect(server.log.filter((l) => l.path !== '/version')).toEqual([]))
  })
})
