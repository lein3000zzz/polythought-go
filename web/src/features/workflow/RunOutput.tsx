import { cn } from 'cn'
import { CircleAlert } from 'lucide-react'
import { useId } from 'react'

import type { Schemas } from '@/api/client'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { formatDuration, formatTime } from '@/lib/format'

import { errorPort } from './graph'
import type { NodeRun } from './runs'
import { TaskStatus } from './TaskStatus'

type Props = {
  run?: NodeRun // undefined: the node did not exist when the execution ran
  kept: boolean // whether the execution kept item samples at all
  // task is the run's, for a Local agent node: while it waits, who has its task (D413).
  task?: { workflowId: string; executionId: string }
}

/** What one node did in the inspected execution: its status, logs, counts and sample items. */
export function RunOutput({ run, kept, task }: Props) {
  if (!run) {
    return (
      <p className="p-4 text-sm text-muted-foreground">
        This node was not part of the workflow when this execution ran.
      </p>
    )
  }

  const ports = Object.entries(run.output ?? {}).sort(([a], [b]) => portOrder(a) - portOrder(b))

  return (
    <div className="flex flex-col gap-4 p-4 text-sm">
      <p className="text-muted-foreground">{runSummary(run)}</p>

      {task && run.status === 'waiting' && (
        <div className="flex flex-wrap items-center gap-2">
          <TaskStatus workflowId={task.workflowId} executionId={task.executionId} />
        </div>
      )}

      {run.error && (
        <Alert variant="destructive">
          <CircleAlert />
          <AlertDescription className="break-words">{run.error}</AlertDescription>
        </Alert>
      )}

      {run.logs && run.logs.length > 0 && <Logs lines={run.logs} />}

      {ports.length > 0 && !kept && (
        <p className="text-muted-foreground">
          Items are kept for runs started with Run only; this one has counts alone.
        </p>
      )}

      {ports.map(([port, count]) => (
        <Port
          key={port}
          port={port}
          count={count}
          samples={run.samples?.[port] ?? []}
          kept={kept}
        />
      ))}
    </div>
  )
}

type PortProps = {
  port: string
  count: number
  samples: Schemas['ItemSample'][]
  kept: boolean
}

function Port({ port, count, samples, kept }: PortProps) {
  return (
    <section className="flex flex-col gap-2">
      <h3 className={port === errorPort ? 'font-medium text-destructive' : 'font-medium'}>
        {port} · {count} {count === 1 ? 'item' : 'items'}
        {kept && samples.length > 0 && samples.length < count && (
          <span className="font-normal text-muted-foreground"> (first {samples.length} shown)</span>
        )}
      </h3>

      {kept && samples.length === 0 && count > 0 && (
        <p className="text-xs text-muted-foreground">Too large to keep.</p>
      )}

      {samples.map((s, i) => (
        <div key={i} className="flex flex-col gap-1">
          {s.error && <p className="text-xs text-destructive">{s.error}</p>}
          {s.json && (
            <pre className="max-h-64 overflow-auto rounded-md bg-muted p-2 font-mono text-xs">
              {JSON.stringify(s.json, null, 2)}
            </pre>
          )}
        </div>
      ))}
    </section>
  )
}

// Logs are the lines the node wrote as it ran, such as its code's ctx.log calls, as text.
function Logs({ lines }: { lines: Schemas['LogLine'][] }) {
  const id = useId()

  return (
    <section className="flex flex-col gap-2" aria-labelledby={id}>
      <h3 id={id} className="font-medium">
        Logs
      </h3>
      <ol className="max-h-64 overflow-auto rounded-md bg-muted p-2 font-mono text-xs">
        {lines.map((line, i) => (
          <li
            key={i}
            className={cn(
              'break-words whitespace-pre-wrap',
              line.level === 'error' && 'text-destructive',
              line.level === 'warn' && 'text-amber-600 dark:text-amber-500',
            )}
          >
            {(line.level === 'warn' || line.level === 'error') && (
              <span className="font-semibold">{line.level} </span>
            )}
            {line.text}
          </li>
        ))}
      </ol>
    </section>
  )
}

// portOrder lists the main port first and the error port last.
function portOrder(port: string): number {
  return port === 'main' ? 0 : port === errorPort ? 2 : 1
}

function runSummary(run: NodeRun): string {
  switch (run.status) {
    case 'skipped':
      return 'Skipped: no items reached this node.'
    case 'waiting':
      return `Waiting since ${formatTime(run.startedAt)}.`
    case 'cancelled':
      return 'Cancelled while it waited.'
  }

  const took = run.finishedAt ? Date.parse(run.finishedAt) - Date.parse(run.startedAt) : 0

  // Retried, it says how many times it ran (D440).
  const tries = run.tries && run.tries > 1 ? `, after ${run.tries} tries` : ''

  return `${run.status === 'failed' ? 'Failed' : 'Succeeded'} in ${formatDuration(took)}${tries}.`
}
