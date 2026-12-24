/** The times in the background, in minutes, after which the app locks: 0 is at once. */
export const lockChoices = [0, 1, 5, 15, 30] as const

export type LockAfter = (typeof lockChoices)[number]

export const defaultLockAfter: LockAfter = 5

export function isLockAfter(n: number | null | undefined): n is LockAfter {
  return lockChoices.some((c) => c === n)
}

export function lockAfterLabel(minutes: LockAfter): string {
  if (minutes === 0) return 'Immediately'
  return minutes === 1 ? 'After 1 minute' : `After ${minutes} minutes`
}

/**
 * Whether the app locks as it comes back: it went to the background at `leftAt`, and
 * was away at least the chosen time. Never having left, it stays as it is. Both times come
 * from the phone's own running time, which nobody can set and which starts anew as it
 * restarts: one that went back says nothing of how long it was, so it locks.
 */
export function shouldLock(leftAt: number | null, now: number, after: number): boolean {
  if (leftAt === null) return false
  return now < leftAt || now - leftAt >= after * 60_000
}
