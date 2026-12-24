import { formatAsOf, freshFor, freshness } from './freshness'

const now = new Date(2026, 11, 12, 18, 30).getTime()
const earlier = new Date(2026, 11, 12, 14, 5).getTime()

describe('freshness', () => {
  it('says nothing of live data', () => {
    const recent = now - freshFor
    expect(freshness({ online: true, updatedAt: recent, failed: false, now })).toEqual({
      kind: 'live',
    })
    // Nothing fetched yet, and nothing wrong: the page says it is loading.
    expect(freshness({ online: true, updatedAt: 0, failed: false, now }).kind).toBe('live')
  })

  it('marks old data by its age, though a request may be under way', () => {
    expect(
      freshness({ online: true, updatedAt: now - freshFor - 1, failed: false, now }),
    ).toMatchObject({ kind: 'stale' })
    expect(freshness({ online: true, updatedAt: earlier, failed: false, now })).toEqual({
      kind: 'stale',
      text: `Showing data as of ${formatAsOf(earlier, now)}.`,
    })
  })

  it('marks data shown offline with when it was fetched', () => {
    const f = freshness({ online: false, updatedAt: earlier, failed: false, now })
    expect(f).toEqual({
      kind: 'stale',
      text: `You are offline. Showing data as of ${formatAsOf(earlier, now)}.`,
    })
  })

  it('marks it too when the last update failed', () => {
    const f = freshness({ online: true, updatedAt: earlier, failed: true, now })
    expect(f.kind).toBe('stale')
    expect(f.kind !== 'live' && f.text).toMatch(/^The last update failed\. Showing data as of/)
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
