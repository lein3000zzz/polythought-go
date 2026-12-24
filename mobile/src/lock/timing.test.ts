import { defaultLockAfter, isLockAfter, lockAfterLabel, lockChoices, shouldLock } from './timing'

const minute = 60_000

describe('the lock timing', () => {
  it('offers at once, 1, 5, 15 and 30 minutes, 5 by default', () => {
    expect(lockChoices).toEqual([0, 1, 5, 15, 30])
    expect(defaultLockAfter).toBe(5)
    expect(lockChoices.map(lockAfterLabel)).toEqual([
      'Immediately',
      'After 1 minute',
      'After 5 minutes',
      'After 15 minutes',
      'After 30 minutes',
    ])
  })

  it('locks once the app was away the chosen time', () => {
    const left = 1_000_000
    expect(shouldLock(left, left + 5 * minute - 1, 5)).toBe(false)
    expect(shouldLock(left, left + 5 * minute, 5)).toBe(true)
    expect(shouldLock(left, left + 29 * minute, 30)).toBe(false)
    expect(shouldLock(left, left + 31 * minute, 30)).toBe(true)
  })

  it('locks at once when asked to, however short the time away', () => {
    expect(shouldLock(1000, 1000, 0)).toBe(true)
  })

  it('does not lock an app that never left', () => {
    expect(shouldLock(null, 10 * minute, 0)).toBe(false)
  })

  it('locks when the clock was set back meanwhile', () => {
    expect(shouldLock(10 * minute, 9 * minute, 30)).toBe(true)
  })

  it('reads a kept choice, and nothing else', () => {
    expect(isLockAfter(15)).toBe(true)
    expect(isLockAfter(7)).toBe(false)
    expect(isLockAfter(null)).toBe(false)
  })
})
