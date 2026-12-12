import { screen, waitFor, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'

import type { Schemas } from '@/api/client'
import { signedIn, workflow } from '@/test/fixtures'
import { renderApp } from '@/test/render'
import { server } from '@/test/server'

type Backtest = Schemas['Backtest']
type Report = Schemas['BacktestReport']

const summary: NonNullable<Backtest['summary']> = {
  startCash: '1000',
  cash: '900.00',
  endEquity: '1050.00',
  pnl: '50.00',
  runs: 3,
  orders: 4,
  fills: 3,
  payouts: 1,
  grainSeconds: 300,
  flags: [{ kind: 'assumedFill', nodeId: 'buy', text: 'Filled at the price.', count: 4 }],
}

const done: Backtest = {
  id: 'bt-1',
  workflowId: 'wf-1',
  workflowName: 'Spreads',
  workflowVersion: 3,
  from: '2026-06-01T00:00:00Z',
  to: '2026-06-08T00:00:00Z',
  cash: '1000',
  status: 'succeeded',
  createdAt: '2026-06-10T00:00:00Z',
  finishedAt: '2026-06-10T00:05:00Z',
  progress: { at: '2026-06-08T00:00:00Z', percent: 100, runs: 3 },
  summary,
}

const running: Backtest = {
  ...done,
  id: 'bt-2',
  workflowId: 'wf-2',
  workflowName: 'Momentum',
  status: 'running',
  finishedAt: undefined,
  progress: { at: '2026-06-03T00:00:00Z', percent: 25, runs: 1 },
  summary: { ...summary, pnl: '-4.00' },
}

const equity: Report['equity'] = [
  { at: '2026-06-01T00:00:00Z', cash: '1000.00', equity: '1000.00', normalized: '1' },
  { at: '2026-06-02T00:00:00Z', cash: '960.00', equity: '980.00', normalized: '0.98' },
  { at: '2026-06-08T00:00:00Z', cash: '900.00', equity: '1050.00', normalized: '1.05' },
]

const results: NonNullable<Report['report']> = {
  pnl: {
    total: '50.00',
    realized: '30.00',
    unrealized: '20.00',
    fees: '1.20',
    returnPercent: '5.00',
  },
  drawdown: {
    dollars: '20.00',
    percent: '2.00',
    high: '1000.00',
    low: '980.00',
    start: '2026-06-01T00:00:00Z',
    bottom: '2026-06-02T00:00:00Z',
    end: '2026-06-03T00:00:00Z',
  },
  trades: [
    {
      marketId: 'm1',
      tokenId: 'yes',
      question: 'Will it rain?',
      outcome: 'Yes',
      opened: '2026-06-01T00:00:00Z',
      closed: '2026-06-05T12:00:00Z',
      closedBy: 'payout',
      open: false,
      bought: '100',
      sold: '100',
      cost: '40.00',
      proceeds: '100.00',
      fees: '0.50',
      held: '0',
      value: '0.00',
      pnl: '60.00',
    },
    {
      marketId: 'm2',
      tokenId: 'up',
      question: 'Up or down?',
      outcome: 'Up',
      opened: '2026-06-02T00:00:00Z',
      open: true,
      bought: '50',
      sold: '0',
      cost: '15.00',
      proceeds: '0.00',
      fees: '0.70',
      held: '50',
      value: '35.00',
      pnl: '20.00',
    },
  ],
  tradeStats: {
    closed: 1,
    open: 1,
    wins: 1,
    losses: 0,
    winRatePercent: '100.00',
    avgWin: '60.00',
    avgLoss: '0.00',
    openPnl: '20.00',
  },
  markets: [
    {
      marketId: 'm1',
      question: 'Will it rain?',
      trades: 1,
      open: 0,
      bought: '40.00',
      realized: '60.00',
      unrealized: '0.00',
      fees: '0.50',
      pnl: '60.00',
    },
  ],
  exposure: { dollars: '55.00', percent: '5.50', at: '2026-06-02T00:00:00Z' },
  approximations: { grainSeconds: 300, lagSeconds: 300, flags: summary.flags },
  runs: { total: 3, succeeded: 2, failed: 1, cancelled: 0, skipped: 0, skippedNodes: 0 },
  sent: [{ nodeId: 'tell', kind: 'telegram', count: 3 }],
  ordersKept: 4,
}

const report: Report = { backtest: done, equity, report: results }

const run: Schemas['Execution'] = {
  id: 'run-1',
  workflowVersion: 3,
  triggeredBy: 'every',
  status: 'failed',
  startedAt: '2026-06-02T00:00:00Z',
  finishedAt: '2026-06-02T00:00:01Z',
  durationMs: 1000,
  runs: [],
  error: 'It broke.',
  test: {
    account: { startedWith: '1000', cash: '960', orders: [], holdings: [] },
    sent: [],
    notes: [],
    backtestId: 'bt-1',
  },
}

function serve() {
  const asked = { runs: [] as URLSearchParams[], saved: [] as unknown[] }

  server.use(
    signedIn,
    http.get('/api/v1/backtests', () =>
      HttpResponse.json({ backtests: [running, done], nextCursor: '' }),
    ),
    http.get('/api/v1/workflows/wf-1', () =>
      HttpResponse.json(
        workflow({
          id: 'wf-1',
          name: 'Spreads',
          nodes: [
            { id: 'every', type: 'trigger.schedule', name: 'Every day', params: {} },
            { id: 'tell', type: 'telegram.send', name: 'Tell me', params: {} },
            { id: 'buy', type: 'trading.placeOrder', name: 'Buy Yes', params: {} },
          ],
        }),
      ),
    ),
    http.get('/api/v1/workflows/wf-1/backtests', () => HttpResponse.json({ backtests: [done] })),
    http.get('/api/v1/workflows/wf-1/backtests/bt-1/report', () => HttpResponse.json(report)),
    http.get('/api/v1/workflows/wf-1/backtests/bt-1/runs', ({ request }) => {
      asked.runs.push(new URL(request.url).searchParams)
      return HttpResponse.json({ executions: [run] })
    }),
    http.get('/api/v1/workflows/wf-1/backtests/bt-1/sent', ({ request }) => {
      const q = new URL(request.url).searchParams
      expect(q.get('node')).toBe('tell')
      expect(q.get('kind')).toBe('telegram')

      return HttpResponse.json({
        items: [
          {
            runId: 'run-1',
            sent: {
              nodeId: 'tell',
              kind: 'telegram',
              to: 'your Telegram',
              payload: { text: 'Bought Yes' },
              at: '2026-06-02T00:00:00Z',
            },
          },
        ],
      })
    }),
    http.post('/api/v1/workflows/wf-1/backtests/bt-1/dataset', async ({ request }) => {
      asked.saved.push(await request.json())
      return HttpResponse.json(
        {
          name: 'spreads-trades',
          keyField: '',
          keepDays: 0,
          keepRows: 0,
          rows: 2,
          bytes: 300,
          createdAt: '2026-06-10T00:00:00Z',
          updatedAt: '2026-06-10T00:00:00Z',
          workflows: [],
        },
        { status: 201 },
      )
    }),
  )

  return asked
}

describe('backtests', () => {
  it('lists every backtest of yours, each opening its report', async () => {
    serve()
    renderApp('/backtests')

    expect(await screen.findByRole('heading', { name: 'Backtests' })).toBeInTheDocument()

    const table = await screen.findByRole('table')
    const rows = within(table).getAllByRole('row')
    expect(rows).toHaveLength(3)

    expect(within(rows[1]).getByText('Running')).toBeInTheDocument()
    expect(within(rows[1]).getByText('Momentum')).toBeInTheDocument()
    expect(within(rows[1]).getByText('−$4.00')).toBeInTheDocument()
    expect(within(rows[1]).getByText('so far, 25%')).toBeInTheDocument()

    expect(within(rows[2]).getByText('Done')).toBeInTheDocument()
    expect(within(rows[2]).getByText('+$50.00')).toBeInTheDocument()
    expect(within(rows[2]).getAllByRole('link')[1]).toHaveAttribute(
      'href',
      '/workflows/wf-1/backtests/bt-1',
    )

    // It is in the top bar.
    expect(
      within(screen.getByRole('navigation', { name: 'Pages' })).getByRole('link', {
        name: 'Backtests',
      }),
    ).toHaveAttribute('href', '/backtests')
  })

  it("lists one workflow's under it", async () => {
    serve()
    renderApp('/workflows/wf-1/backtests')

    expect(await screen.findByRole('heading', { name: 'Backtests of Spreads' })).toBeInTheDocument()
    expect(await screen.findAllByRole('row')).toHaveLength(2)
    expect(screen.getByRole('link', { name: 'Back to the workflow' })).toHaveAttribute(
      'href',
      '/workflows/wf-1',
    )
  })

  it('reports what a backtest came to, its runs and what it would have sent', async () => {
    const asked = serve()
    const { user } = renderApp('/workflows/wf-1/backtests/bt-1')

    expect(
      await screen.findByRole('heading', { name: 'Backtest of Spreads', level: 1 }),
    ).toBeInTheDocument()

    const headline = await screen.findByRole('region', { name: 'Headline numbers' })
    for (const [name, value] of [
      ['End equity', '$1,050.00'],
      ['Profit or loss', '+$50.00'],
      ['Realized', '+$30.00'],
      ['Unrealized at the end', '+$20.00'],
      ['Fees', '$1.20'],
      ['Max drawdown', '$20.00'],
      ['Win rate', '100%'],
      ['Most held at once', '$55.00'],
      ['Prices every', '5 minutes, up to 5 minutes late'],
    ]) {
      const term = within(headline).getByText(name, { selector: 'dt' })
      expect(term.nextElementSibling).toHaveTextContent(value)
    }

    // The equity curve, drawn, and said in words.
    const chart = screen.getByRole('img', { name: /Equity curve/ })
    expect(chart).toHaveAccessibleName(/From \$1,000\.00 to \$1,050\.00/)
    expect(within(chart).getByText('Equity: 3 points')).toBeInTheDocument()

    const drawdown = screen.getByRole('region', { name: 'Drawdown' })
    expect(drawdown).toHaveTextContent('$20.00 (2%)')
    expect(drawdown).toHaveTextContent('Back at its high')

    const trades = screen.getByRole('region', { name: 'Trades' })
    expect(trades).toHaveTextContent('a win rate of 100%')
    expect(trades).toHaveTextContent('1 still open at the end, counted apart')
    expect(within(trades).getByText('Will it rain? · Yes')).toBeInTheDocument()
    expect(within(trades).getByText('paid out')).toBeInTheDocument()
    expect(within(trades).getByText('Open at the end')).toBeInTheDocument()

    expect(screen.getByRole('region', { name: 'By market' })).toHaveTextContent('Will it rain?')

    const flags = screen.getByRole('region', { name: 'Approximations' })
    expect(flags).toHaveTextContent('every 5 minutes, up to 5 minutes late')
    expect(flags).toHaveTextContent('Buy Yes: Filled at the price. (4 times)')

    // What it would have sent, counted by node, and listed.
    const sent = screen.getByRole('region', { name: 'Would have sent' })
    expect(within(sent).getByText('Tell me')).toBeInTheDocument()
    await user.click(within(sent).getByRole('button', { name: 'List them' }))
    const list = await within(sent).findByRole('list', { name: 'What Tell me would have sent' })
    expect(list).toHaveTextContent('Bought Yes')
    expect(within(list).getByRole('link', { name: 'Open its run' })).toHaveAttribute(
      'href',
      '/workflows/wf-1?run=run-1',
    )

    // Its runs open in the editor, and narrow by outcome.
    const runs = screen.getByRole('region', { name: 'Runs' })
    expect(runs).toHaveTextContent('3 runs: 2 succeeded, 1 failed')
    const listed = await within(runs).findByRole('list', { name: 'Backtest runs' })
    expect(within(listed).getByRole('link')).toHaveAttribute('href', '/workflows/wf-1?run=run-1')
    expect(within(listed).getByText('started by Every day')).toBeInTheDocument()

    await user.selectOptions(within(runs).getByLabelText('Outcome'), 'failed')
    await waitFor(() => expect(asked.runs.at(-1)?.get('outcome')).toBe('failed'))

    // Its tables download, and its trades save as a dataset.
    const exports = screen.getByRole('region', { name: 'Exports' })
    expect(within(exports).getByRole('link', { name: 'Trades (CSV)' })).toHaveAttribute(
      'href',
      '/api/v1/workflows/wf-1/backtests/bt-1/csv/trades',
    )
    expect(within(exports).getByRole('link', { name: 'Orders (CSV)' })).toHaveAttribute(
      'href',
      '/api/v1/workflows/wf-1/backtests/bt-1/csv/orders',
    )

    const name = within(exports).getByLabelText('Dataset name')
    await user.clear(name)
    await user.type(name, 'spreads-trades')
    await user.click(within(exports).getByRole('button', { name: 'Save' }))
    expect(await within(exports).findByRole('status')).toHaveTextContent(
      'Saved as spreads-trades, 2 rows.',
    )
    expect(asked.saved).toEqual([{ table: 'trades', name: 'spreads-trades' }])

    // Another of yours to compare it with.
    const compare = screen.getByLabelText('Compare with')
    await user.selectOptions(compare, 'bt-2')
    expect(await screen.findByRole('heading', { name: 'Compare backtests' })).toBeInTheDocument()
  })

  it('follows one that runs, the report coming once it ends', async () => {
    serve()
    server.use(
      http.get('/api/v1/workflows/wf-1/backtests/bt-1/report', () =>
        HttpResponse.json({
          backtest: { ...running, id: 'bt-1', workflowId: 'wf-1' },
          equity: equity.slice(0, 2),
        } satisfies Report),
      ),
    )
    renderApp('/workflows/wf-1/backtests/bt-1')

    expect(await screen.findByRole('progressbar', { name: 'Progress' })).toHaveAttribute(
      'aria-valuenow',
      '25',
    )
    expect(screen.getByText(/come once it ends/)).toBeInTheDocument()
    expect(screen.queryByRole('region', { name: 'Trades' })).not.toBeInTheDocument()
    expect(screen.getByRole('img', { name: /Equity curve/ })).toBeInTheDocument()
  })

  it('compares two, saying how they differ', async () => {
    serve()
    server.use(
      http.get('/api/v1/backtests/compare', ({ request }) => {
        const q = new URL(request.url).searchParams
        expect([q.get('a'), q.get('b')]).toEqual(['bt-1', 'bt-3'])

        const other: Report = {
          backtest: { ...done, id: 'bt-3', workflowVersion: 4, cash: '500' },
          equity: [
            { at: '2026-06-01T00:00:00Z', cash: '500.00', equity: '500.00', normalized: '1' },
            { at: '2026-06-08T00:00:00Z', cash: '500.00', equity: '550.00', normalized: '1.1' },
          ],
          report: { ...results, trades: [], pnl: { ...results.pnl, returnPercent: '10.00' } },
        }

        return HttpResponse.json({
          a: { ...report, report: { ...results, trades: [] } },
          b: other,
          differences: [
            { kind: 'version', text: 'They replay two versions of the workflow: 3 and 4.' },
            { kind: 'cash', text: 'They started with different cash: $1000.00 and $500.00.' },
          ],
        } satisfies Schemas['BacktestComparison'])
      }),
    )
    renderApp('/backtests/compare?a=bt-1&b=bt-3')

    expect(await screen.findByText(/two versions of the workflow: 3 and 4/)).toBeInTheDocument()
    expect(screen.getByText(/different cash/)).toBeInTheDocument()

    const numbers = screen.getByRole('region', { name: 'Key numbers' })
    const ret = within(numbers).getByRole('rowheader', { name: 'Return' }).closest('tr')!
    expect(
      within(ret)
        .getAllByRole('cell')
        .map((c) => c.textContent),
    ).toEqual(['5%', '10%'])

    const chart = screen.getByRole('img', { name: /Equity curves, as returns/ })
    expect(chart).toHaveAccessibleName(/A ends at 5%, B ends at 10%/)
    expect(within(chart).getByText('A: Spreads, v3: 3 points')).toBeInTheDocument()
    expect(within(chart).getByText('B: Spreads, v4: 2 points')).toBeInTheDocument()

    expect(screen.getByRole('region', { name: 'Flags of A' })).toHaveTextContent(
      'Filled at the price.',
    )
  })
})
