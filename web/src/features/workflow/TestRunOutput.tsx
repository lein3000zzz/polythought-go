import { FlaskConical } from 'lucide-react'

import type { SentItem, TestRun } from '@/api/testruns'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { formatDollars, formatShares, formatTime, shortAddress } from '@/lib/format'

import { orderText, resultText } from '../trading/orderText'
import { sentKinds } from './testRun'

type Props = {
  test: TestRun
  name: (nodeId: string) => string // a node's name, as the canvas shows it
}

/**
 * What a test run did instead of acting: its own paper account's orders and what they
 * left, what it would have sent, and where it went otherwise than a real run would.
 */
export function TestRunOutput({ test, name }: Props) {
  const { account } = test

  return (
    <div className="flex flex-col gap-5 p-4 text-sm">
      <Alert>
        <FlaskConical />
        <AlertTitle>A test run: nothing real changed</AlertTitle>
        <AlertDescription>
          {test.draft ? 'It ran the draft as it was then. ' : ''}
          Pick a node to see what it did.
        </AlertDescription>
      </Alert>

      <section aria-label="Paper orders" className="flex flex-col gap-2">
        <h3 className="font-medium">Paper orders</h3>
        <p className="text-muted-foreground">
          On a paper account made for this run and thrown away after it: started with{' '}
          {formatDollars(account.startedWith)}, ended with {formatDollars(account.cash)}.
        </p>

        {account.orders.length === 0 ? (
          <p className="text-muted-foreground">It placed no orders.</p>
        ) : (
          <ul className="flex flex-col gap-1">
            {account.orders.map((o) => (
              <li key={o.id} className="rounded-md border px-3 py-2">
                <span className="block">{orderText(o)}</span>
                <span className="block text-muted-foreground">{resultText(o)}</span>
                <span className="block text-xs text-muted-foreground">
                  {name(o.nodeId)} · {shortAddress(o.tokenId)}
                </span>
              </li>
            ))}
          </ul>
        )}

        {account.holdings.length > 0 && (
          <ul className="flex flex-col gap-1">
            {account.holdings.map((h) => (
              <li key={`${h.tokenId}-${h.trader ?? ''}`} className="text-muted-foreground">
                Holding {formatShares(h.shares)} shares of {shortAddress(h.tokenId)}, which cost{' '}
                {formatDollars(h.cost)}
              </li>
            ))}
          </ul>
        )}
      </section>

      <section aria-label="Would have sent" className="flex flex-col gap-2">
        <h3 className="font-medium">Would have sent</h3>
        {test.sent.length === 0 ? (
          <p className="text-muted-foreground">Nothing: it would have sent nothing out.</p>
        ) : (
          <SentList items={test.sent} name={name} />
        )}
      </section>

      {test.notes.length > 0 && (
        <section aria-label="Notes" className="flex flex-col gap-2">
          <h3 className="font-medium">Unlike a real run</h3>
          <ul className="flex flex-col gap-1">
            {test.notes.map((n, i) => (
              <li key={i}>
                <span className="font-medium">{name(n.nodeId)}:</span> {n.text}
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  )
}

type NodeProps = { test: TestRun; nodeId: string }

/** What one node of a test run would have sent, and where it went otherwise. */
export function NodeTestOutput({ test, nodeId }: NodeProps) {
  const sent = test.sent.filter((s) => s.nodeId === nodeId)
  const notes = test.notes.filter((n) => n.nodeId === nodeId)
  const orders = test.account.orders.filter((o) => o.nodeId === nodeId)

  if (sent.length === 0 && notes.length === 0 && orders.length === 0) return null

  return (
    <div className="flex flex-col gap-3 border-t p-4 text-sm">
      <h3 className="flex items-center gap-2 font-medium">
        <FlaskConical className="size-4" /> In this test run
      </h3>

      {orders.map((o) => (
        <p key={o.id}>
          Paper order: {orderText(o)}.{' '}
          <span className="text-muted-foreground">{resultText(o)}</span>
        </p>
      ))}

      {sent.length > 0 && <SentList items={sent} />}

      {notes.map((n, i) => (
        <p key={i} className="text-muted-foreground">
          {n.text}
        </p>
      ))}
    </div>
  )
}

function SentList({ items, name }: { items: SentItem[]; name?: (nodeId: string) => string }) {
  return (
    <ul className="flex flex-col gap-2">
      {items.map((s, i) => (
        <li key={i} className="rounded-md border px-3 py-2">
          <span className="flex flex-wrap items-center gap-2">
            <Badge variant="outline">{sentKinds[s.kind] ?? s.kind}</Badge>
            {s.method && <span className="font-mono text-xs">{s.method}</span>}
            <span className="min-w-0 break-all">to {s.to}</span>
          </span>
          <span className="block text-xs text-muted-foreground">
            {name ? `${name(s.nodeId)} · ` : ''}
            {formatTime(s.at)}
            {s.headers &&
              s.headers.length > 0 &&
              ` · headers ${s.headers.join(', ')}, values not kept`}
          </span>
          <details className="mt-1">
            <summary className="cursor-pointer text-xs text-muted-foreground">
              What it would have sent
            </summary>
            <pre className="mt-1 max-h-64 overflow-auto rounded-md bg-muted p-2 font-mono text-xs">
              {typeof s.payload === 'string' ? s.payload : JSON.stringify(s.payload, null, 2)}
            </pre>
          </details>
        </li>
      ))}
    </ul>
  )
}
