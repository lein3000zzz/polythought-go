/** What a screen says of how current its data is. */
export type Freshness =
  | { kind: 'live' }
  | { kind: 'stale'; text: string }
  | { kind: 'none'; text: string }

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
 * How current a screen's data is. Offline, or when the server could not be reached, it
 * shows what it had, marked with when it was fetched; with nothing kept, it says so.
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
  if (online && !failed) return { kind: 'live' }

  const why = online ? 'The server could not be reached.' : 'You are offline.'

  if (updatedAt === 0) return { kind: 'none', text: `${why} Nothing is saved to show yet.` }

  return { kind: 'stale', text: `${why} Showing data as of ${formatAsOf(updatedAt, now)}.` }
}
