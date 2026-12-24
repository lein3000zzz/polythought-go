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

/** The mode a workflow trades in, as the stats know it: only once it has traded. */
export function modeLabel(w: Schemas['WorkflowStats']): string {
  if (!w.trading) return 'Not traded yet'
  return w.trading.mode === 'live' ? 'Live' : 'Paper'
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
