import { onlineManager } from '@tanstack/react-query'
import { fireEvent, screen, waitFor } from '@testing-library/react-native'

import { keys } from '@/api/keys'
import { stats } from '@/test/fixtures'
import { mockRouter } from '@/test/mocks'
import { keptCache, memoryPersister, press, renderSignedIn } from '@/test/render'
import { apiError, fakeServer, json } from '@/test/server'

import WorkflowsScreen from '@/app/(main)/workflows'

function workflowsServer(resting = 0) {
  const server = fakeServer()
  const off: string[] = []
  server.on('GET /workflows/stats', () => json(stats))
  server.on('GET /workflows/:id/trading/setup', () => json({ mode: 'live', resting }))
  server.on('POST /workflows/:id/deactivate', ({ path, query }) => {
    off.push(`${path}?${query}`)
    return json({ id: 'w-spread', active: false })
  })
  return { ...server, off }
}

// Android's switch is flipped, not pressed.
const flip = async (name: string) =>
  fireEvent(await screen.findByLabelText(name), 'valueChange', false)

afterEach(() => onlineManager.setOnline(true))

describe('Workflows', () => {
  it('lists each with its status, mode and last run, those on first', async () => {
    await renderSignedIn(<WorkflowsScreen />, workflowsServer())

    await screen.findByText('Alpha')
    const names = screen.getAllByRole('button').map((b) => b.props.accessibilityLabel as string)
    expect(names).toEqual([
      'Alpha. On. Paper. Last run failed 1 h ago.',
      'Spread watch. On. Live. Last run succeeded 5 min ago.',
      'Copy a trader. Off. Live, no orders yet. No runs yet.',
    ])

    await press(/^Alpha/)
    expect(mockRouter.push).toHaveBeenCalledWith({
      pathname: '/workflow/[id]',
      params: { id: 'w-alpha' },
    })
  })

  it('switches one off after asking, and cannot switch one on', async () => {
    const server = workflowsServer()
    await renderSignedIn(<WorkflowsScreen />, server)

    expect(await screen.findByLabelText('Copy a trader is off')).toBeDisabled()
    await flip('Spread watch is on')
    await screen.findByText('Switch off Spread watch?')
    expect(server.off).toEqual([])
    await press('Switch it off')

    await waitFor(() => expect(server.off).toEqual(['/workflows/w-spread/deactivate?']))
  })

  it('asks about live orders resting', async () => {
    const server = workflowsServer(2)
    await renderSignedIn(<WorkflowsScreen />, server)

    await flip('Spread watch is on')
    expect(await screen.findByText(/It has 2 live orders resting/)).toBeOnTheScreen()
    await press('Switch off, cancel orders')

    await waitFor(() =>
      expect(server.off).toEqual(['/workflows/w-spread/deactivate?cancelOrders=true']),
    )
  })

  it('still switches one off when the server does not say what rests', async () => {
    const server = workflowsServer()
    server.on('GET /workflows/:id/trading/setup', () => apiError(502, 'upstream_unavailable'))
    await renderSignedIn(<WorkflowsScreen />, server)

    await flip('Spread watch is on')
    expect(await screen.findByText(/It may have live orders resting/)).toBeOnTheScreen()
    await press('Switch off, keep orders')

    await waitFor(() => expect(server.off).toHaveLength(1))
  })

  it('says orders may still be being cancelled when no answer comes, and looks again', async () => {
    const server = workflowsServer(2)
    server.on('POST /workflows/:id/deactivate', () =>
      Promise.reject(new TypeError('Network request failed')),
    )
    await renderSignedIn(<WorkflowsScreen />, server)
    await flip('Spread watch is on')
    await screen.findByText(/It has 2 live orders resting/)
    const before = server.log.filter((l) => l.path === '/workflows/stats').length

    await press('Switch off, cancel orders')
    expect(await screen.findByText(/may still be cancelling its orders/)).toBeOnTheScreen()
    expect(screen.queryByText(/Could not reach/)).toBeNull()
    await waitFor(() =>
      expect(server.log.filter((l) => l.path === '/workflows/stats').length).toBeGreaterThan(
        before,
      ),
    )
  })

  it.each([
    [
      'that some are left',
      () => json({ mode: 'live', resting: 1 }),
      /1 live order is still resting/,
    ],
    [
      'that it is not known',
      () => apiError(502, 'upstream_unavailable'),
      /all cancelled is not known/,
    ],
  ])('says %s once it is off, as the answer alone does not', async (_, setup, text) => {
    const server = workflowsServer(2)
    await renderSignedIn(<WorkflowsScreen />, server)
    await flip('Spread watch is on')
    await screen.findByText(/It has 2 live orders resting/)
    server.on('GET /workflows/:id/trading/setup', setup)
    await press('Switch off, cancel orders')
    expect(await screen.findByText(text)).toBeOnTheScreen()
  })

  it('says nothing more once none is left', async () => {
    const server = workflowsServer(2)
    await renderSignedIn(<WorkflowsScreen />, server)
    await flip('Spread watch is on')
    await screen.findByText(/It has 2 live orders resting/)
    server.on('GET /workflows/:id/trading/setup', () => json({ mode: 'live', resting: 0 }))
    await press('Switch off, cancel orders')
    await waitFor(() => expect(server.off).toHaveLength(1))
    await waitFor(() => expect(screen.getByLabelText('Spread watch is on')).toBeEnabled())
    expect(screen.queryByText(/The workflow is off/)).toBeNull()
  })

  it('says it could not reach the server when no orders were to be cancelled', async () => {
    const server = workflowsServer(2)
    server.on('POST /workflows/:id/deactivate', () =>
      Promise.reject(new TypeError('Network request failed')),
    )
    await renderSignedIn(<WorkflowsScreen />, server)
    await flip('Spread watch is on')
    await press('Switch off, keep orders')
    expect(await screen.findByText(/^Could not reach the server/)).toBeOnTheScreen()
  })

  it('says so when it could not switch one off', async () => {
    const server = workflowsServer()
    server.on('POST /workflows/:id/deactivate', () => apiError(403, 'browser_only'))
    await renderSignedIn(<WorkflowsScreen />, server)

    await flip('Spread watch is on')
    await press('Switch it off')
    expect(await screen.findByText(/^This can only be done in a browser/)).toBeOnTheScreen()
  })

  it('shows the last list offline, marked, with every switch disabled', async () => {
    onlineManager.setOnline(false)
    const server = workflowsServer()
    const persister = memoryPersister(keptCache(Date.now() - 3_600_000, [[keys.stats, stats]]))
    await renderSignedIn(<WorkflowsScreen />, server, { persister })

    expect(await screen.findByText(/^You are offline\. Showing data as of /)).toBeOnTheScreen()
    for (const s of screen.getAllByLabelText(/ is (on|off)$/)) expect(s).toBeDisabled()
    expect(server.log).toEqual([])
  })

  it('says offline that nothing was kept', async () => {
    onlineManager.setOnline(false)
    await renderSignedIn(<WorkflowsScreen />, workflowsServer())
    expect(
      await screen.findByText('You are offline. Nothing is saved to show yet.'),
    ).toBeOnTheScreen()
  })
})
