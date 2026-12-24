import type { Schemas } from '@/api/client'
import { formatDateTime, formatDollars, formatShares } from '@/lib/format'

import { orderStatusLabels } from './labels'

type Order = Schemas['Order']

/**
 * What an order asked for, as the web app words it: Buy 20 shares at up to 0.535, GTC. The
 * price is its limit, to the last decimal: what it paid is in its fills. A settlement is
 * a holding its market closed, not a sale.
 */
export function orderText(o: Order): string {
  if (o.type === 'SETTLE') return `Settled at ${o.price}`

  const size = o.dollars ? formatDollars(o.dollars) : `${formatShares(o.shares ?? '0')} shares`
  const limit = o.side === 'buy' ? `up to ${o.price}` : `${o.price} or more`
  const until = o.expiresAt ? ` until ${formatDateTime(o.expiresAt)}` : ''

  return `${o.side === 'buy' ? 'Buy' : 'Sell'} ${size} at ${limit}, ${o.type}${until}`
}

/** What came of an order: Filled: 20 shares for $10.60, $0.05 in fees. Refused: why. */
export function resultText(o: Order): string {
  // A live fill whose trade failed was undone.
  const fills = o.fills.filter((f) => f.status !== 'failed')
  const sum = (of: 'shares' | 'dollars' | 'fee') =>
    String(fills.reduce((n, f) => n + Number(f[of]), 0))

  const parts: string[] = []
  // One resting, cancelled or expired may have been filled in part.
  if (fills.length > 0) {
    const filled = `${formatShares(sum('shares'))} shares for ${formatDollars(sum('dollars'))}`
    parts.push(o.status === 'filled' || o.status === 'partial' ? filled : `filled ${filled}`)
    if (Number(sum('fee')) > 0) parts.push(`${formatDollars(sum('fee'))} in fees`)
  }
  if (o.reason) parts.push(o.reason)
  // A paper order resting on the book waits behind what the book had at its price.
  if (o.status === 'open' && o.queueAhead !== undefined) {
    parts.push(`${formatShares(o.queueAhead)} shares ahead of it in the queue`)
  }
  // Counted at match, followed until its trades are final on chain.
  if (fills.some((f) => f.status !== undefined && f.status !== 'confirmed')) {
    parts.push('confirming on chain')
  }

  const status = orderStatusLabels[o.status]
  return parts.length > 0 ? `${status}: ${parts.join(', ')}` : status
}
