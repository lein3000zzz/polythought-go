import { useId, useState } from 'react'

import {
  type Backtest,
  type BacktestFlag,
  going,
  useBacktest,
  useBacktestRuns,
  useBacktests,
  useCancelBacktest,
  useStartBacktest,
} from '@/api/backtests'
import { ErrorAlert } from '@/components/ErrorAlert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { formatDateTime, formatDollars, formatProfit } from '@/lib/format'

import { ExecutionStatus } from './ExecutionStatus'

type Props = {
  workflowId: string
  version?: number // the version saved
  dirty: boolean // the canvas has changes not saved
  nameOf: (nodeId: string) => string
  onClose: () => void
  onOpenRun: (executionId: string) => void
}

const day = 24 * 60 * 60 * 1000

/** A time as a datetime-local input takes it, in UTC, to the minute. */
function toInput(ms: number): string {
  return new Date(ms).toISOString().slice(0, 16)
}

/** Today's midnight, UTC. */
function midnight(): number {
  const now = new Date()

  return Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate())
}

/** A datetime-local input's value, read as UTC; undefined for none. */
function fromInput(value: string): string | undefined {
  if (!value) return undefined

  const ms = Date.parse(`${value}:00Z`)

  return Number.isNaN(ms) ? undefined : new Date(ms).toISOString()
}

const statusLabels: Record<Backtest['status'], string> = {
  queued: 'Waiting its turn',
  running: 'Running',
  succeeded: 'Done',
  failed: 'Failed',
  cancelled: 'Cancelled',
}

const flagLabels: Record<BacktestFlag['kind'], string> = {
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

/**
 * The step of the prices a backtest went by, and how late they may be: a price is known
 * only once its bucket ended, so up to one bucket late.
 */
function pricesEvery(seconds: number): string {
  const step = grain(seconds)
  return `${step}, up to ${step} late`
}

/** The step of the prices a backtest went by: 1 minute, 5 minutes, 3 hours. */
function grain(seconds: number): string {
  if (seconds >= 3600) {
    const h = seconds / 3600
    return h === 1 ? '1 hour' : `${h} hours`
  }

  const m = Math.max(1, Math.round(seconds / 60))

  return m === 1 ? '1 minute' : `${m} minutes`
}

/**
 * Backtests of the workflow as saved: a form for a new one, and the latest one's status,
 * progress, summary, flags and runs. Each run opens on the canvas, as an execution does.
 */
export function BacktestDialog({ workflowId, version, dirty, nameOf, onClose, onOpenRun }: Props) {
  const id = useId()
  const list = useBacktests(workflowId)
  const [chosen, setChosen] = useState<string>()
  const [asking, setAsking] = useState(false)

  const shownId = chosen ?? list.data?.[0]?.id
  const shown = useBacktest(workflowId, asking ? undefined : shownId)

  // The week to today, to begin with.
  const [from, setFrom] = useState(() => toInput(midnight() - 7 * day))
  const [to, setTo] = useState(() => toInput(midnight()))
  const [cash, setCash] = useState('')
  const [problem, setProblem] = useState<string>()

  const start = useStartBacktest(workflowId)
  const cancel = useCancelBacktest(workflowId)

  // A form for a new one, when asked for, or while there is none yet to show.
  const form = asking || (chosen === undefined && list.isSuccess && list.data.length === 0)

  function begin() {
    setProblem(undefined)

    const f = fromInput(from)
    const t = fromInput(to)

    if (!f || !t) {
      setProblem('Give the period: when it starts and when it ends.')
      return
    }

    start.mutate(
      { from: f, to: t, cash: cash.trim() || undefined, version },
      {
        onSuccess: (b) => {
          setChosen(b.id)
          setAsking(false)
        },
      },
    )
  }

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>Backtest</DialogTitle>
          <DialogDescription>
            Replays the workflow as saved over a past period, on a simulated clock: its schedules
            fire as they would have, its nodes read data as it was then, and its orders fill on
            paper against what really traded. Nothing reaches the outside.
          </DialogDescription>
        </DialogHeader>

        {list.isError && <ErrorAlert error={list.error} />}

        {form ? (
          <section aria-label="New backtest" className="flex flex-col gap-3">
            {dirty && (
              <p role="status" className="text-sm text-amber-700 dark:text-amber-400">
                Save your changes first: a backtest replays the workflow as saved.
              </p>
            )}

            <div className="grid gap-3 sm:grid-cols-2">
              <div className="flex flex-col gap-1">
                <Label htmlFor={`${id}-from`}>From (UTC)</Label>
                <Input
                  id={`${id}-from`}
                  type="datetime-local"
                  value={from}
                  onChange={(e) => setFrom(e.target.value)}
                />
              </div>
              <div className="flex flex-col gap-1">
                <Label htmlFor={`${id}-to`}>To (UTC)</Label>
                <Input
                  id={`${id}-to`}
                  type="datetime-local"
                  value={to}
                  onChange={(e) => setTo(e.target.value)}
                />
              </div>
            </div>

            <div className="flex flex-col gap-1">
              <Label htmlFor={`${id}-cash`}>Starting cash ($)</Label>
              <Input
                id={`${id}-cash`}
                inputMode="decimal"
                placeholder="What a paper account starts with"
                value={cash}
                onChange={(e) => setCash(e.target.value)}
              />
            </div>

            <p className="text-xs text-muted-foreground">
              It runs on the server in the background, one of yours at a time. Close this and come
              back: it shows your latest backtest.
            </p>
          </section>
        ) : (
          shown.data && (
            <Shown
              workflowId={workflowId}
              backtest={shown.data}
              nameOf={nameOf}
              onOpenRun={(runId) => {
                onOpenRun(runId)
                onClose()
              }}
            />
          )
        )}

        {!form && list.data && list.data.length > 1 && (
          <section aria-label="Earlier backtests" className="flex flex-col gap-1">
            <h3 className="text-sm font-medium">Earlier backtests</h3>
            <ul className="flex flex-col text-sm">
              {list.data.map((b) => (
                <li key={b.id}>
                  <Button
                    variant="link"
                    size="sm"
                    className="h-auto px-0"
                    disabled={b.id === shownId}
                    onClick={() => setChosen(b.id)}
                  >
                    {formatDateTime(b.from)} to {formatDateTime(b.to)}: {statusLabels[b.status]}
                  </Button>
                </li>
              ))}
            </ul>
          </section>
        )}

        {problem && (
          <p role="alert" className="text-sm text-destructive">
            {problem}
          </p>
        )}
        {start.isError && <ErrorAlert error={start.error} title="The backtest did not start" />}
        {cancel.isError && <ErrorAlert error={cancel.error} />}

        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            Close
          </Button>
          {form ? (
            <Button disabled={dirty || start.isPending} onClick={begin}>
              {start.isPending ? 'Starting…' : 'Start backtest'}
            </Button>
          ) : (
            <>
              {going(shown.data) && (
                <Button
                  variant="outline"
                  disabled={cancel.isPending}
                  onClick={() => shown.data && cancel.mutate(shown.data.id)}
                >
                  Cancel backtest
                </Button>
              )}
              <Button onClick={() => setAsking(true)}>New backtest</Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

type ShownProps = {
  workflowId: string
  backtest: Backtest
  nameOf: (nodeId: string) => string
  onOpenRun: (executionId: string) => void
}

/** A backtest: how far it has come, what it came to, what it flagged, and its runs. */
function Shown({ workflowId, backtest: b, nameOf, onOpenRun }: ShownProps) {
  const runs = useBacktestRuns(workflowId, b.id, b.status !== 'queued')
  const s = b.summary

  return (
    <section aria-label="The backtest" className="flex flex-col gap-3 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <Badge variant={b.status === 'failed' ? 'destructive' : 'outline'}>
          {statusLabels[b.status]}
        </Badge>
        <span>
          {formatDateTime(b.from)} to {formatDateTime(b.to)}, starting with {formatDollars(b.cash)}
        </span>
      </div>

      {b.status !== 'queued' && (
        <div className="flex flex-col gap-1">
          <div
            role="progressbar"
            aria-label="Progress"
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={b.progress.percent}
            className="h-2 overflow-hidden rounded-full bg-muted"
          >
            <div className="h-full bg-primary" style={{ width: `${b.progress.percent}%` }} />
          </div>
          <p className="text-xs text-muted-foreground">
            {b.progress.percent}% of its period
            {b.progress.at && `, up to ${formatDateTime(b.progress.at)}`}, {b.progress.runs}{' '}
            {b.progress.runs === 1 ? 'run' : 'runs'}
          </p>
        </div>
      )}

      {b.error && (
        <p role={b.status === 'failed' ? 'alert' : 'status'} className="text-muted-foreground">
          {b.error}
        </p>
      )}

      {s && (
        <dl className="grid grid-cols-2 gap-x-4 gap-y-1 sm:grid-cols-4">
          <Fact name="End equity" value={formatDollars(s.endEquity)} />
          <Fact name="Profit or loss" value={formatProfit(s.pnl)} />
          <Fact name="Cash at the end" value={formatDollars(s.cash)} />
          <Fact name="Runs" value={String(s.runs)} />
          <Fact name="Orders" value={String(s.orders)} />
          <Fact name="Fills" value={String(s.fills)} />
          <Fact name="Payouts" value={String(s.payouts)} />
          <Fact name="Prices every" value={pricesEvery(s.grainSeconds)} />
        </dl>
      )}

      {s?.stopped && <p role="status">{s.stopped}</p>}

      {s && s.flags.length > 0 && (
        <section aria-label="Flags" className="flex flex-col gap-1">
          <h3 className="font-medium">Where it could not be wholly true to the past</h3>
          <ul className="flex flex-col gap-1">
            {s.flags.map((f, i) => (
              <li key={i} className="flex flex-col">
                <span>
                  <Badge variant="outline" className="mr-2">
                    {flagLabels[f.kind]}
                  </Badge>
                  {f.nodeId && <span className="font-medium">{nameOf(f.nodeId)}: </span>}
                  {f.text}
                  {f.count > 1 && <span className="text-muted-foreground"> ({f.count} times)</span>}
                </span>
              </li>
            ))}
          </ul>
        </section>
      )}

      {b.status !== 'queued' && (
        <section aria-label="Runs" className="flex flex-col gap-1">
          <h3 className="font-medium">Runs</h3>
          {runs.isError && <ErrorAlert error={runs.error} />}
          {runs.data?.length === 0 && <p className="text-muted-foreground">No runs yet.</p>}
          <ul className="max-h-56 overflow-y-auto rounded-md border">
            {runs.data?.map((e) => (
              <li key={e.id}>
                <button
                  type="button"
                  className="flex w-full items-center gap-2 px-3 py-1 text-left hover:bg-muted"
                  onClick={() => onOpenRun(e.id)}
                >
                  <ExecutionStatus status={e.status} />
                  <span>{formatDateTime(e.startedAt)}</span>
                  <span className="text-muted-foreground">started by {nameOf(e.triggeredBy)}</span>
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}
    </section>
  )
}

function Fact({ name, value }: { name: string; value: string }) {
  return (
    <div className="flex flex-col">
      <dt className="text-xs text-muted-foreground">{name}</dt>
      <dd className="font-medium">{value}</dd>
    </div>
  )
}
