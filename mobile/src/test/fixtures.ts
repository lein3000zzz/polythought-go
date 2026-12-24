import type { Schemas } from '@/api/client'

const totals = (profit: string, workflows: number, today: string): Schemas['StatsTotals'] => ({
  workflows,
  profit,
  today: { known: true, profit: today, unknown: 0 },
  realized: '0',
  unrealized: '0',
  positions: 0,
  unpriced: 0,
  volume: '0',
  orders: 0,
  wins: 0,
  closed: 0,
})

const minutesAgo = (m: number) => new Date(Date.now() - m * 60_000).toISOString()

export const stats: Schemas['WorkflowsOverview'] = {
  at: minutesAgo(0),
  dayStart: minutesAgo(60),
  timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone,
  paper: totals('12.4', 2, '1.5'),
  live: totals('-3.2', 1, '-0.7'),
  day: { runs: 40, failed: 3 },
  week: { runs: 200, failed: 9 },
  traders: [],
  workflows: [
    {
      id: 'w-spread',
      name: 'Spread watch',
      mode: 'live',
      active: true,
      runs: {
        day: { runs: 10, failed: 0 },
        week: { runs: 70, failed: 1 },
        last: { id: 'e1', status: 'succeeded', startedAt: minutesAgo(5) },
      },
      trading: {
        mode: 'live',
        profit: '-3.2',
        realized: '0',
        unrealized: '0',
        positions: 1,
        unpriced: 0,
        volume: '40',
        orders: 2,
        wins: 0,
        closed: 0,
      },
    },
    {
      id: 'w-copy',
      name: 'Copy a trader',
      // Set to use real money, and not traded yet.
      mode: 'live',
      active: false,
      runs: { day: { runs: 0, failed: 0 }, week: { runs: 3, failed: 0 } },
    },
    {
      id: 'w-alpha',
      name: 'Alpha',
      mode: 'paper',
      active: true,
      runs: {
        day: { runs: 30, failed: 3 },
        week: { runs: 127, failed: 8 },
        last: { id: 'e2', status: 'failed', startedAt: minutesAgo(90) },
      },
      trading: {
        mode: 'paper',
        profit: '12.4',
        realized: '2',
        unrealized: '10.4',
        positions: 3,
        unpriced: 0,
        volume: '300',
        orders: 9,
        wins: 1,
        closed: 2,
      },
    },
  ],
}

export const me = (liveStopped = false) =>
  ({
    id: 'user-1',
    email: 'ada@example.com',
    role: 'user',
    liveStopped,
    liveStoppedAt: liveStopped ? '2026-12-12T10:00:00Z' : undefined,
  }) as unknown as Schemas['User']

export const confirmations = (pending: number): Schemas['ConfirmationList'] => ({
  confirmations: Array.from({ length: pending + 1 }, (_, i) => ({
    id: `c${i}`,
    kind: 'run',
    asker: 'an API token',
    what: 'Run "Spread watch" by hand, which trades live',
    createdAt: minutesAgo(1),
    expiresAt: minutesAgo(-10),
    // One decided already: only those pending count.
    status: i < pending ? 'pending' : 'refused',
  })),
})
