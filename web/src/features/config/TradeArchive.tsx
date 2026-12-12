import { useTradeArchive } from '@/api/settings'
import { ErrorAlert } from '@/components/ErrorAlert'
import { Skeleton } from '@/components/ui/skeleton'
import { formatBytes } from '@/lib/format'

const counts = new Intl.NumberFormat()

function plural(n: number, one: string, many: string): string {
  return `${counts.format(n)} ${n === 1 ? one : many}`
}

/** What the trade archive holds against its cap, and the markets it is reading now. */
export function TradeArchive() {
  const archive = useTradeArchive()

  if (archive.isPending) return <Skeleton className="h-5 w-72" />
  if (archive.isError) return <ErrorAlert error={archive.error} />

  const a = archive.data

  return (
    <div className="flex flex-col gap-1 border-t pt-4 text-sm">
      <p>
        {`It holds ${plural(a.trades, 'trade', 'trades')} of ${plural(a.markets, 'market', 'markets')}: `}
        {`${formatBytes(a.bytes)} of its ${formatBytes(a.cap)} cap, ${formatBytes(a.disk)} on disk.`}
      </p>
      {(a.running > 0 || a.queued > 0) && (
        <p className="text-muted-foreground">
          Reading {plural(a.running, 'market', 'markets')} from Polymarket now
          {a.queued > 0 ? `, ${counts.format(a.queued)} waiting for their turn` : ''}.
        </p>
      )}
    </div>
  )
}
