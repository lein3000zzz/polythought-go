import type { Backtest, BacktestFlag } from '@/api/backtests'
import { Badge } from '@/components/ui/badge'

import { flagLabels, statusLabels } from './labels'

/** A backtest's status, as a badge. */
export function StatusBadge({ status }: { status: Backtest['status'] }) {
  return (
    <Badge variant={status === 'failed' ? 'destructive' : 'outline'}>{statusLabels[status]}</Badge>
  )
}

/** A number and what it is, in a list of them. */
export function Fact({ name, value, note }: { name: string; value: string; note?: string }) {
  return (
    <div className="flex flex-col">
      <dt className="text-xs text-muted-foreground">{name}</dt>
      <dd className="font-medium">
        {value}
        {note && <span className="block text-xs font-normal text-muted-foreground">{note}</span>}
      </dd>
    </div>
  )
}

/** Where a backtest could not be wholly true to the past, each with how often. */
export function FlagList({
  flags,
  nameOf,
}: {
  flags: BacktestFlag[]
  nameOf?: (nodeId: string) => string
}) {
  if (flags.length === 0) {
    return <p className="text-sm text-muted-foreground">Nothing flagged.</p>
  }

  return (
    <ul className="flex flex-col gap-1 text-sm">
      {flags.map((f, i) => (
        <li key={i}>
          <Badge variant="outline" className="mr-2">
            {flagLabels[f.kind]}
          </Badge>
          {f.nodeId && <span className="font-medium">{nameOf?.(f.nodeId) ?? f.nodeId}: </span>}
          {f.text}
          {f.count > 1 && <span className="text-muted-foreground"> ({f.count} times)</span>}
        </li>
      ))}
    </ul>
  )
}
