import { screen, waitFor } from '@testing-library/react-native'

import { stats } from '@/test/fixtures'
import { mockParams } from '@/test/mocks'
import { press, renderSignedIn } from '@/test/render'
import { apiError, fakeServer, json } from '@/test/server'

import WorkflowScreen from '@/app/workflow/[id]'

const at = '2026-12-12T10:00:00Z'

function workflowServer({ cashKnown = true } = {}) {
  const server = fakeServer()
  server.on('GET /workflows/stats', () => json(stats))
  server.on('GET /workflows/w-spread/trading', () =>
    json({ account: { mode: 'live', profit: '-3.2', worth: '36.8', cashKnown, open: true } }),
  )
  server.on('GET /workflows/w-spread/executions', () =>
    json({
      executions: [
        { id: 'e0', status: 'running', startedAt: at, durationMs: 0 },
        { id: 'e1', status: 'succeeded', startedAt: at, durationMs: 850 },
        {
          id: 'e2',
          status: 'failed',
          startedAt: at,
          durationMs: 1200,
          error: 'the book was empty',
        },
      ],
    }),
  )
  server.on('GET /workflows/w-spread/orders', () =>
    json({
      orders: [
        {
          id: 'o1',
          type: 'GTC',
          side: 'buy',
          shares: '20',
          price: '0.535',
          status: 'partial',
          mode: 'live',
          fills: [{ shares: '5', dollars: '2.65', fee: '0' }],
          at,
        },
      ],
    }),
  )
  server.on('GET /workflows/w-spread/trading/setup', () => json({ mode: 'live', resting: 0 }))
  server.on('POST /workflows/w-spread/deactivate', () => json({ id: 'w-spread', active: false }))
  return server
}

beforeEach(() => {
  mockParams.current = { id: 'w-spread' }
})

describe('A workflow', () => {
  it('shows what it made, its runs and its orders', async () => {
    await renderSignedIn(<WorkflowScreen />, workflowServer())

    expect(await screen.findByText('Spread watch')).toBeOnTheScreen()
    expect(await screen.findByLabelText('Live profit: down $3.20')).toBeOnTheScreen()
    expect(screen.getByLabelText('Worth $36.80')).toBeOnTheScreen()
    expect(await screen.findByText('the book was empty')).toBeOnTheScreen()
    expect(await screen.findByText('Buy 20 shares at up to 0.535, GTC')).toBeOnTheScreen()
    expect(screen.getByText(/^Partly filled: 5 shares for \$2\.65\. Live, /)).toBeOnTheScreen()
    // A run still going has no length yet.
    expect(screen.getByText(/850 ms/)).toBeOnTheScreen()
    expect(screen.queryByText(/ 0 ms/)).toBeNull()
  })

  it('shows no worth when the wallet’s cash is not known', async () => {
    await renderSignedIn(<WorkflowScreen />, workflowServer({ cashKnown: false }))

    expect(await screen.findByLabelText('Worth: not known just now')).toBeOnTheScreen()
    expect(screen.queryByText('$36.80')).toBeNull()
    expect(screen.getByText(/cash could not be read/)).toBeOnTheScreen()
  })

  it('says it is set to trade live before its first order', async () => {
    mockParams.current = { id: 'w-copy' }
    await renderSignedIn(<WorkflowScreen />, workflowServer())
    expect(await screen.findByText('Off. Live, no orders yet.')).toBeOnTheScreen()
  })

  it('switches off after asking', async () => {
    const server = workflowServer()
    await renderSignedIn(<WorkflowScreen />, server)

    await press('Switch off')
    await press('Switch it off')
    await waitFor(() =>
      expect(server.log).toContainEqual(
        expect.objectContaining({ method: 'POST', path: '/workflows/w-spread/deactivate' }),
      ),
    )
  })

  it('says a workflow deleted meanwhile is gone', async () => {
    const server = workflowServer()
    mockParams.current = { id: 'w-gone' }
    server.on('GET /workflows/:id/orders', () => apiError(404, 'not_found', 'workflow not found'))
    await renderSignedIn(<WorkflowScreen />, server)

    expect(await screen.findByText('This workflow is gone.')).toBeOnTheScreen()
    expect(await screen.findByText('Workflow not found')).toBeOnTheScreen()
  })
})
