import { screen, waitFor } from '@testing-library/react-native'

import { stats } from '@/test/fixtures'
import { mockParams } from '@/test/mocks'
import { press, renderSignedIn } from '@/test/render'
import { apiError, fakeServer, json } from '@/test/server'

import WorkflowScreen from '@/app/workflow/[id]'

const at = '2026-12-12T10:00:00Z'

function workflowServer() {
  const server = fakeServer()
  server.on('GET /workflows/stats', () => json(stats))
  server.on('GET /workflows/w-spread/trading', () =>
    json({ account: { mode: 'live', profit: '-3.2', worth: '36.8', open: true } }),
  )
  server.on('GET /workflows/w-spread/executions', () =>
    json({
      executions: [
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
        { id: 'o1', side: 'buy', shares: '20', price: '0.45', status: 'open', mode: 'live', at },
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
    expect(await screen.findByText('Buy 20 shares at $0.45')).toBeOnTheScreen()
    expect(screen.getByText(/^Resting, live, /)).toBeOnTheScreen()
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
