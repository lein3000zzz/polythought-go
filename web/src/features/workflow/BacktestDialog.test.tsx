import { QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { MemoryRouter } from 'react-router'
import { describe, expect, it, vi } from 'vitest'

import type { Schemas } from '@/api/client'
import { createQueryClient } from '@/api/queryClient'
import { server } from '@/test/server'

import { BacktestDialog } from './BacktestDialog'

type Backtest = Schemas['Backtest']

const done: Backtest = {
  id: 'bt-1',
  workflowId: 'wf-1',
  workflowName: 'Spreads',
  workflowVersion: 4,
  from: '2026-06-01T00:00:00Z',
  to: '2026-06-08T00:00:00Z',
  cash: '1000',
  status: 'succeeded',
  createdAt: '2026-06-10T00:00:00Z',
  progress: { at: '2026-06-08T00:00:00Z', percent: 100, runs: 7 },
  summary: {
    startCash: '1000',
    cash: '940.02',
    endEquity: '1012.35',
    pnl: '12.35',
    runs: 7,
    orders: 7,
    fills: 6,
    payouts: 1,
    grainSeconds: 300,
    flags: [
      {
        kind: 'assumedFill',
        nodeId: 'buy',
        text: 'Filled at the historical price plus the assumed spread.',
        count: 3,
      },
    ],
  },
}

function renderDialog(props: Partial<Parameters<typeof BacktestDialog>[0]> = {}) {
  const queryClient = createQueryClient()
  queryClient.setDefaultOptions({ queries: { retry: false } })

  const onOpenRun = vi.fn()
  const onClose = vi.fn()

  render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <BacktestDialog
          workflowId="wf-1"
          version={4}
          dirty={false}
          nameOf={(id) => (id === 'buy' ? 'Buy Yes' : id)}
          onClose={onClose}
          onOpenRun={onOpenRun}
          {...props}
        />
      </MemoryRouter>
    </QueryClientProvider>,
  )

  return { user: userEvent.setup(), onOpenRun, onClose }
}

describe('BacktestDialog', () => {
  it('starts a backtest of the saved version, and follows it', async () => {
    let started: unknown
    let reads = 0

    server.use(
      http.get('/api/v1/workflows/wf-1/backtests', () => HttpResponse.json({ backtests: [] })),
      http.post('/api/v1/workflows/wf-1/backtests', async ({ request }) => {
        started = await request.json()
        return HttpResponse.json({ ...done, status: 'queued', summary: undefined }, { status: 202 })
      }),
      http.get('/api/v1/workflows/wf-1/backtests/bt-1', () => {
        reads++
        return HttpResponse.json(done)
      }),
      http.get('/api/v1/workflows/wf-1/backtests/bt-1/runs', () =>
        HttpResponse.json({ executions: [] }),
      ),
    )

    const { user } = renderDialog()

    const from = await screen.findByLabelText('From (UTC)')
    await user.clear(from)
    await user.type(from, '2026-06-01T00:00')
    const to = screen.getByLabelText('To (UTC)')
    await user.clear(to)
    await user.type(to, '2026-06-08T00:00')
    await user.type(screen.getByLabelText('Starting cash ($)'), '1000')
    await user.click(screen.getByRole('button', { name: 'Start backtest' }))

    await waitFor(() =>
      expect(started).toEqual({
        from: '2026-06-01T00:00:00.000Z',
        to: '2026-06-08T00:00:00.000Z',
        cash: '1000',
        version: 4,
      }),
    )

    // It shows how it came out once it is read.
    await waitFor(() => expect(reads).toBeGreaterThan(0))
    const shown = await screen.findByRole('region', { name: 'The backtest' })
    expect(within(shown).getByText('Done')).toBeInTheDocument()
    expect(within(shown).getByText('$1,012.35')).toBeInTheDocument()
    expect(within(shown).getByText('+$12.35')).toBeInTheDocument()
    expect(within(shown).getByText('5 minutes, up to 5 minutes late')).toBeInTheDocument()

    // Once it ended, its report is a link away.
    expect(within(shown).getByRole('link', { name: 'Open the report' })).toHaveAttribute(
      'href',
      '/workflows/wf-1/backtests/bt-1',
    )
    expect(screen.getByRole('link', { name: 'All its backtests' })).toHaveAttribute(
      'href',
      '/workflows/wf-1/backtests',
    )
  })

  it('shows the latest backtest, its flags, and opens its runs', async () => {
    server.use(
      http.get('/api/v1/workflows/wf-1/backtests', () => HttpResponse.json({ backtests: [done] })),
      http.get('/api/v1/workflows/wf-1/backtests/bt-1', () => HttpResponse.json(done)),
      http.get('/api/v1/workflows/wf-1/backtests/bt-1/runs', () =>
        HttpResponse.json({
          executions: [
            {
              id: 'ex-7',
              workflowVersion: 4,
              triggeredBy: 'every',
              status: 'succeeded',
              startedAt: '2026-06-07T00:00:00Z',
              durationMs: 0,
              runs: [],
              test: {
                account: { startedWith: '1000', cash: '940', orders: [], holdings: [] },
                sent: [],
                notes: [],
                backtestId: 'bt-1',
              },
            },
          ],
        }),
      ),
    )

    const { user, onOpenRun } = renderDialog()

    const flags = await screen.findByRole('region', { name: 'Flags' })
    expect(within(flags).getByText('Assumed fill')).toBeInTheDocument()
    expect(within(flags).getByText(/Buy Yes/)).toBeInTheDocument()
    expect(within(flags).getByText(/3 times/)).toBeInTheDocument()

    const runs = screen.getByRole('region', { name: 'Runs' })
    await user.click(await within(runs).findByRole('button', { name: /started by every/ }))
    expect(onOpenRun).toHaveBeenCalledWith('ex-7')
  })

  it('asks to save first: a backtest replays the workflow as saved', async () => {
    server.use(
      http.get('/api/v1/workflows/wf-1/backtests', () => HttpResponse.json({ backtests: [] })),
    )

    renderDialog({ dirty: true })

    expect(await screen.findByText(/Save your changes first/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Start backtest' })).toBeDisabled()
  })

  it('cancels one that runs', async () => {
    let cancelled = false
    const running: Backtest = {
      ...done,
      status: 'running',
      progress: { at: '2026-06-03T00:00:00Z', percent: 28, runs: 2 },
      summary: undefined,
    }

    server.use(
      http.get('/api/v1/workflows/wf-1/backtests', () =>
        HttpResponse.json({ backtests: [running] }),
      ),
      http.get('/api/v1/workflows/wf-1/backtests/bt-1', () =>
        HttpResponse.json(
          cancelled
            ? { ...running, status: 'cancelled', error: 'Cancelled by its owner.' }
            : running,
        ),
      ),
      http.get('/api/v1/workflows/wf-1/backtests/bt-1/runs', () =>
        HttpResponse.json({ executions: [] }),
      ),
      http.post('/api/v1/workflows/wf-1/backtests/bt-1/cancel', () => {
        cancelled = true
        return HttpResponse.json({
          ...running,
          status: 'cancelled',
          error: 'Cancelled by its owner.',
        })
      }),
    )

    const { user } = renderDialog()

    expect(await screen.findByRole('progressbar', { name: 'Progress' })).toHaveAttribute(
      'aria-valuenow',
      '28',
    )
    await user.click(screen.getByRole('button', { name: 'Cancel backtest' }))
    await waitFor(() => expect(cancelled).toBe(true))
    expect(await screen.findByText('Cancelled by its owner.')).toBeInTheDocument()
  })
})
