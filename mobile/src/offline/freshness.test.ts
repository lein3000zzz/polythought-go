import { formatAsOf, freshness } from './freshness'

const now = new Date(2026, 11, 12, 18, 30).getTime()
const earlier = new Date(2026, 11, 12, 14, 5).getTime()

describe('freshness', () => {
  it('says nothing of live data', () => {
    expect(freshness({ online: true, updatedAt: earlier, failed: false, now })).toEqual({
      kind: 'live',
    })
  })

  it('marks data shown offline with when it was fetched', () => {
    const f = freshness({ online: false, updatedAt: earlier, failed: false, now })
    expect(f).toEqual({
      kind: 'stale',
      text: `You are offline. Showing data as of ${formatAsOf(earlier, now)}.`,
    })
  })

  it('marks it too when the server could not be reached', () => {
    const f = freshness({ online: true, updatedAt: earlier, failed: true, now })
    expect(f.kind).toBe('stale')
    expect(f.kind !== 'live' && f.text).toMatch(/^The server could not be reached\. Showing data as of/)
  })

  it('says when nothing was kept to show', () => {
    expect(freshness({ online: false, updatedAt: 0, failed: false, now })).toEqual({
      kind: 'none',
      text: 'You are offline. Nothing is saved to show yet.',
    })
  })

  it('gives the time for data from today, and the day too for older data', () => {
    const time = new Intl.DateTimeFormat(undefined, { hour: 'numeric', minute: '2-digit' })
    const day = new Intl.DateTimeFormat(undefined, {
      month: 'short',
      day: 'numeric',
      hour: 'numeric',
      minute: '2-digit',
    })
    const yesterday = new Date(2026, 11, 11, 9, 0).getTime()

    expect(formatAsOf(earlier, now)).toBe(time.format(earlier))
    expect(formatAsOf(yesterday, now)).toBe(day.format(yesterday))
  })
})
