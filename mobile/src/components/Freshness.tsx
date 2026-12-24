import { freshness } from '@/offline/freshness'
import { useNow } from '@/lib/useNow'
import { useOnline } from '@/offline/online'

import { Banner } from './Banner'

type QueryState = { dataUpdatedAt: number; isError: boolean; data?: unknown }

/**
 * Says when a screen's data is not live: offline, or with the server out of reach, it
 * shows what was kept and when it was fetched. Actions are off meanwhile (useOnline).
 */
export function Freshness({ queries }: { queries: QueryState[] }) {
  const online = useOnline()
  const now = useNow()

  const kept = queries.filter((q) => q.data !== undefined && q.dataUpdatedAt > 0)
  const updatedAt = kept.length > 0 ? Math.min(...kept.map((q) => q.dataUpdatedAt)) : 0
  const f = freshness({ online, updatedAt, failed: queries.some((q) => q.isError), now })

  if (f.kind === 'live') return null

  return <Banner tone={f.kind === 'none' ? 'danger' : 'info'} text={f.text} />
}
