import type { Schemas } from '@/api/client'
import { stats } from '@/test/fixtures'

import { modeLabel } from './labels'
import { otherMidnight, todayIn } from './today'

type Workflow = Schemas['WorkflowStats']

const at = '2026-12-24T12:00:00Z'
const noon = Date.parse(at)
const hour = 3_600_000
const london = { ...stats, at, timeZone: 'Europe/London' }

describe('todayIn', () => {
  it('gives each mode its own', () => {
    expect(todayIn(london, 'paper', noon)).toEqual({ known: true, profit: '1.5' })
    expect(todayIn(london, 'live', noon)).toEqual({ known: true, profit: '-0.7' })
  })

  it('says for how many workflows it is not known, and gives no number', () => {
    const unknown = (n: number) => ({
      ...london,
      live: { ...london.live, today: { known: false, unknown: n } },
    })
    expect(todayIn(unknown(1), 'live', noon)).toEqual({ known: false, why: 'For 1 workflow' })
    expect(todayIn(unknown(3), 'live', noon)).toEqual({ known: false, why: 'For 3 workflows' })
    expect(todayIn(unknown(3), 'paper', noon).known).toBe(true)
  })

  it('does not take what was kept from another day for today, by the zone it counts in', () => {
    expect(todayIn(london, 'paper', noon + 11 * hour).known).toBe(true)
    expect(todayIn(london, 'paper', noon + 13 * hour)).toEqual({
      known: false,
      why: 'The data here is from another day',
    })
    // Midnight comes 9 hours sooner in Tokyo.
    const tokyo = { ...london, timeZone: 'Asia/Tokyo' }
    expect(todayIn(tokyo, 'paper', noon + 2 * hour).known).toBe(true)
    expect(todayIn(tokyo, 'paper', noon + 4 * hour).known).toBe(false)
  })

  it('takes a zone this phone does not know', () => {
    const far = { ...london, timeZone: 'Mars/Olympus' }
    expect(todayIn(far, 'paper', noon).known).toBe(true)
    expect(todayIn(far, 'paper', noon + 48 * hour).known).toBe(false)
  })

  it('takes a server from before it counted days', () => {
    const { today: _, ...paper } = stats.paper
    const { timeZone: __, dayStart: ___, ...old } = stats
    const older = { ...old, paper } as unknown as typeof stats
    expect(todayIn(older, 'paper', noon)).toEqual({
      known: false,
      why: 'This server does not count it yet',
    })
    expect(otherMidnight(older)).toBeUndefined()
  })
})

describe('modeLabel', () => {
  const [traded, untraded] = stats.workflows as [Workflow, Workflow]

  it('says live before the first live order too', () => {
    expect(modeLabel(traded)).toBe('Live')
    expect(modeLabel(untraded)).toBe('Live, no orders yet')
    expect(modeLabel({ ...untraded, mode: 'paper' })).toBe('Paper, no orders yet')
    expect(modeLabel({ ...untraded, mode: 'none' })).toBe('Places no orders')
  })

  it('takes a server from before it gave the mode', () => {
    const older = (w: Workflow) => ({ ...w, mode: undefined }) as unknown as Workflow
    expect(modeLabel(older(traded))).toBe('Live')
    expect(modeLabel(older(untraded))).toBe('Not traded yet')
  })
})
