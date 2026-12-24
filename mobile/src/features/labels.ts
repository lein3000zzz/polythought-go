import type { Schemas } from '@/api/client'
import { formatAgo } from '@/lib/format'

type RunStatus = Schemas['LastRun']['status']

export const runStatusLabels: Record<RunStatus, string> = {
  running: 'Running',
  waiting: 'Waiting',
  succeeded: 'Succeeded',
  failed: 'Failed',
  cancelled: 'Cancelled',
}

/**
 * The mode a workflow is set to trade in, before its first order too, so one about to use
 * real money says so.
 */
export function modeLabel(w: Schemas['WorkflowStats']): string {
  // An older server gives the mode only of one that has traded.
  const mode = (w.mode as typeof w.mode | undefined) ?? w.trading?.mode
  if (!mode) return 'Not traded yet'
  if (mode === 'none') return 'Places no orders'

  const label = mode === 'live' ? 'Live' : 'Paper'
  return w.trading ? label : `${label}, no orders yet`
}

/** Last run succeeded 5 min ago. */
export function lastRunLabel(w: Schemas['WorkflowStats'], now: number): string {
  const run = w.runs.last
  if (!run) return 'No runs yet'

  return `Last run ${runStatusLabels[run.status].toLowerCase()} ${formatAgo(run.startedAt, now)}`
}

/** On. Live. Last run succeeded 5 min ago. */
export function workflowSummary(w: Schemas['WorkflowStats'], now: number): string {
  return `${w.active ? 'On' : 'Off'}. ${modeLabel(w)}. ${lastRunLabel(w, now)}.`
}

export const orderStatusLabels: Record<Schemas['Order']['status'], string> = {
  filled: 'Filled',
  partial: 'Partly filled',
  open: 'Resting',
  canceled: 'Cancelled',
  expired: 'Expired',
  unfilled: 'Not filled',
  refused: 'Refused',
  pending: 'Pending',
  failed: 'Failed',
}
