import type { Backtest, BacktestFlag, RunOutcome } from '@/api/backtests'
import type { Schemas } from '@/api/client'
import { formatDateTime } from '@/lib/format'

export const statusLabels: Record<Backtest['status'], string> = {
  queued: 'Waiting its turn',
  running: 'Running',
  succeeded: 'Done',
  failed: 'Failed',
  cancelled: 'Cancelled',
}

export const flagLabels: Record<BacktestFlag['kind'], string> = {
  lookahead: 'Read as it is now',
  live: 'Ran live',
  skipped: 'Skipped',
  assumedFill: 'Assumed fill',
  recordedFill: 'Recorded quote',
  noTrades: 'No past trades',
  queue: 'No recorded depth',
  copySizing: 'Copy sizing',
  dropped: 'Schedule time passed over',
  assumedBook: 'Assumed book',
  reconstructed: 'Rebuilt positions',
  weather: 'Weather',
  note: 'Note',
}

export const outcomeLabels: Record<RunOutcome, string> = {
  succeeded: 'Succeeded',
  failed: 'Failed',
  cancelled: 'Cancelled',
  skipped: 'Skipped a node',
}

export const sentLabels: Record<Schemas['SentItem']['kind'], string> = {
  telegram: 'Telegram message',
  question: 'Telegram question',
  webhook: 'Webhook',
  http: 'HTTP request',
  dataset: 'Dataset rows',
  agentTask: 'Task for your agents',
}

/** The step of the prices a backtest went by: 1 minute, 5 minutes, 3 hours. */
export function grain(seconds: number): string {
  if (seconds >= 3600) {
    const h = seconds / 3600
    return h === 1 ? '1 hour' : `${h} hours`
  }

  const m = Math.max(1, Math.round(seconds / 60))

  return m === 1 ? '1 minute' : `${m} minutes`
}

/**
 * The step of the prices a backtest went by, and how late they may be: a price is known
 * only once its bucket ended, so up to one bucket late.
 */
export function pricesEvery(seconds: number): string {
  const step = grain(seconds)
  return `${step}, up to ${step} late`
}

/** A backtest's period, as its times. */
export function period(b: Pick<Backtest, 'from' | 'to'>): string {
  return `${formatDateTime(b.from)} to ${formatDateTime(b.to)}`
}

/** A percent from a decimal's text: 12.5%. */
export function formatPercent(text: string): string {
  const n = Number(text)
  return `${n.toLocaleString(undefined, { maximumFractionDigits: 2 })}%`
}
