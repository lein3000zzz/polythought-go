/** What a screen says of how current its data is. */
export type Freshness =
  { kind: 'live' } | { kind: 'stale'; text: string } | { kind: 'none'; text: string }

const time = new Intl.DateTimeFormat(undefined, { hour: 'numeric', minute: '2-digit' })
const dayAndTime = new Intl.DateTimeFormat(undefined, {
  month: 'short',
  day: 'numeric',
  hour: 'numeric',
  minute: '2-digit',
})

/** 14:05 today, else Mar 3, 14:05. */
export function formatAsOf(at: number, now: number): string {
  const sameDay = new Date(at).toDateString() === new Date(now).toDateString()
  return (sameDay ? time : dayAndTime).format(at)
}

/**
 * How old data may be and still pass for live, in milliseconds. A page fetches its data
 * again each minute: two missed and it says so.
 */
export const freshFor = 150_000

/**
 * How current a screen's data is. Offline, after the last try to fetch it failed, or once
 * it is old, whether or not a request is under way, it is marked with when it was fetched.
 */
export function freshness({
  online,
  updatedAt,
  failed,
  now,
}: {
  online: boolean
  /** When the data shown was fetched; 0 for none. */
  updatedAt: number
  /** The last try to fetch it failed. */
  failed: boolean
  now: number
}): Freshness {
  const old = updatedAt > 0 && now - updatedAt > freshFor
  if (online && !failed && !old) return { kind: 'live' }

  const why = !online ? 'You are offline. ' : failed ? 'The last update failed. ' : ''

  if (updatedAt === 0) return { kind: 'none', text: `${why}Nothing is saved to show yet.` }

  return { kind: 'stale', text: `${why}Showing data as of ${formatAsOf(updatedAt, now)}.` }
}
