import type { Schemas } from '@/api/client'
import { phoneZone } from '@/lib/zone'

type Stats = Schemas['WorkflowsOverview']

export type Today = { known: true; profit: string } | { known: false; why: string }

function dayIn(at: number, timeZone: string): string {
  try {
    return new Intl.DateTimeFormat('en-CA', { timeZone, dateStyle: 'short' }).format(at)
  } catch {
    // A zone the server knows and this phone does not: its own day is the closest.
    return new Date(at).toDateString()
  }
}

/**
 * What the workflows in a mode made today, or in words why that is not known: never as 0.
 * Data kept from another day says nothing of today, and neither does a server from before
 * it counted days.
 */
export function todayIn(stats: Stats, mode: 'paper' | 'live', now: number): Today {
  // Absent from an older server, whatever the types say.
  const today = stats[mode].today as Schemas['TodayTotal'] | undefined
  if (!today) return { known: false, why: 'This server does not count it yet' }

  if (dayIn(Date.parse(stats.at), stats.timeZone) !== dayIn(now, stats.timeZone)) {
    return { known: false, why: 'The data here is from another day' }
  }

  if (!today.known || today.profit === undefined) {
    const n = today.unknown
    return { known: false, why: `For ${n === 1 ? '1 workflow' : `${n} workflows`}` }
  }

  return { known: true, profit: today.profit }
}

/** When today started, where it is not the phone's own midnight. */
export function otherMidnight(stats: Stats): string | undefined {
  const zone = stats.timeZone as string | undefined
  return zone && zone !== phoneZone() ? `Today counts from midnight in ${zone}.` : undefined
}
