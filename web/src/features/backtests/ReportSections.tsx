import { Download } from 'lucide-react'
import { type ReactNode, useId, useState } from 'react'
import { Link } from 'react-router'

import {
  type Backtest,
  type BacktestResults,
  type BacktestTable,
  csvURL,
  type EquityPoint,
  type RunFilter,
  type RunOutcome,
  type SentFilter,
  useBacktestRunPages,
  useBacktestSent,
  useSaveBacktestDataset,
} from '@/api/backtests'
import type { Schemas } from '@/api/client'
import { EquityChart } from '@/components/EquityChart'
import { ErrorAlert } from '@/components/ErrorAlert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { ExecutionStatus } from '@/features/workflow/ExecutionStatus'
import { formatDateTime, formatDollars, formatProfit, formatShares } from '@/lib/format'

import { formatPercent, outcomeLabels, sentLabels } from './labels'

/** A part of the report, with its heading as its name. */
export function Section({
  title,
  description,
  actions,
  children,
}: {
  title: string
  description?: ReactNode
  actions?: ReactNode
  children: ReactNode
}) {
  const id = useId()

  return (
    <section aria-labelledby={id} className="flex flex-col gap-3">
      <div className="flex flex-wrap items-end justify-between gap-2">
        <div className="flex flex-col gap-1">
          <h2 id={id} className="font-heading text-base font-semibold">
            {title}
          </h2>
          {description && <p className="text-sm text-muted-foreground">{description}</p>}
        </div>
        {actions}
      </div>
      {children}
    </section>
  )
}

const seconds = (iso: string) => Date.parse(iso) / 1000

/** The equity curve, its deepest drawdown shaded, and what it shows in words. */
export function EquitySection({
  equity,
  report,
  backtest,
}: {
  equity: EquityPoint[]
  report?: BacktestResults
  backtest: Backtest
}) {
  const points = equity.map((p) => ({ x: seconds(p.at), y: Number(p.equity) }))
  const dd = report?.drawdown
  const last = equity.at(-1)
  const band =
    dd?.start && Number(dd.dollars) > 0
      ? { from: seconds(dd.start), to: seconds(dd.end ?? last?.at ?? backtest.to) }
      : undefined

  let summary = 'No points yet.'
  if (points.length > 0) {
    const ys = points.map((p) => p.y)
    summary =
      `From ${formatDollars(equity[0].equity)} to ${formatDollars(last!.equity)}, ` +
      `between ${formatDollars(String(Math.min(...ys)))} and ${formatDollars(String(Math.max(...ys)))}.`
    if (band) summary += ' The deepest drawdown is shaded.'
  }

  return (
    <Section
      title="Equity curve"
      description="Cash and holdings at their last price known then: after each run, fill and payout, and each hour while it held something. Each hour keeps its last value, and its highest and lowest."
    >
      <EquityChart
        label="Equity curve"
        summary={summary}
        x="time"
        unit="dollars"
        band={band}
        series={[{ label: 'Equity', points }]}
      />
    </Section>
  )
}

/** The deepest drawdown, in words. */
export function DrawdownSection({ report }: { report: BacktestResults }) {
  const dd = report.drawdown

  return (
    <Section
      title="Drawdown"
      description="The deepest fall of equity from a high, over every value on the curve, in dollars and in percent of the high."
    >
      {Number(dd.dollars) > 0 && dd.start && dd.bottom ? (
        <p className="text-sm">
          {formatDollars(dd.dollars)} ({formatPercent(dd.percent)}): from {formatDollars(dd.high)}{' '}
          on {formatDateTime(dd.start)} down to {formatDollars(dd.low)} on{' '}
          {formatDateTime(dd.bottom)}.{' '}
          {dd.end
            ? `Back at its high on ${formatDateTime(dd.end)}.`
            : 'It was not back at its high by the end.'}
        </p>
      ) : (
        <p className="text-sm text-muted-foreground">Its equity never fell below a high.</p>
      )}
    </Section>
  )
}

const tradePage = 50

/** Its trades, a page at a time, with their win rate. */
export function TradesSection({ report }: { report: BacktestResults }) {
  const [shown, setShown] = useState(tradePage)
  const s = report.tradeStats
  const trades = report.trades.slice(0, shown)

  return (
    <Section
      title="Trades"
      description={
        <>
          A trade is a position in one outcome of a market, from the buy that opened it to the sale
          or payout that closed it. {s.closed} closed, {s.wins} won and {s.losses} lost: a win rate
          of {formatPercent(s.winRatePercent)}. An average win of {formatDollars(s.avgWin)} and loss
          of {formatDollars(s.avgLoss)}.{' '}
          {s.open > 0 &&
            `${s.open} still open at the end, counted apart: ${formatProfit(s.openPnl)} at their last prices.`}
        </>
      }
    >
      {report.trades.length === 0 ? (
        <p className="text-sm text-muted-foreground">It made no trades.</p>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Opened</TableHead>
              <TableHead>Closed</TableHead>
              <TableHead>Market</TableHead>
              <TableHead className="text-right">Shares</TableHead>
              <TableHead className="text-right">Cost</TableHead>
              <TableHead className="text-right">Proceeds</TableHead>
              <TableHead className="text-right">Fees</TableHead>
              <TableHead className="text-right">Profit or loss</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {trades.map((t, i) => (
              <TableRow key={i}>
                <TableCell className="whitespace-nowrap">{formatDateTime(t.opened)}</TableCell>
                <TableCell className="whitespace-nowrap">
                  {t.closed ? (
                    <>
                      {formatDateTime(t.closed)}
                      <span className="block text-xs text-muted-foreground">
                        {t.closedBy === 'payout' ? 'paid out' : 'sold'}
                      </span>
                    </>
                  ) : (
                    <span className="text-muted-foreground">Open at the end</span>
                  )}
                </TableCell>
                <TableCell className="max-w-72 truncate" title={market(t)}>
                  {market(t)}
                </TableCell>
                <TableCell className="text-right">
                  {formatShares(t.bought)}
                  {t.open && (
                    <span className="block text-xs text-muted-foreground">
                      {formatShares(t.held)} held
                    </span>
                  )}
                </TableCell>
                <TableCell className="text-right">{formatDollars(t.cost)}</TableCell>
                <TableCell className="text-right">
                  {formatDollars(t.proceeds)}
                  {t.open && (
                    <span className="block text-xs text-muted-foreground">
                      {formatDollars(t.value)} held
                    </span>
                  )}
                </TableCell>
                <TableCell className="text-right">{formatDollars(t.fees)}</TableCell>
                <TableCell className="text-right">{formatProfit(t.pnl)}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}

      {report.trades.length > shown && (
        <Button
          variant="outline"
          className="self-center"
          onClick={() => setShown((n) => n + tradePage)}
        >
          Show more trades ({report.trades.length - shown} more)
        </Button>
      )}
    </Section>
  )
}

function market(t: Schemas['BacktestTrade']): string {
  if (!t.question) return t.tokenId

  return t.outcome ? `${t.question} · ${t.outcome}` : t.question
}

/** Its profit and loss by market. */
export function MarketsSection({ report }: { report: BacktestResults }) {
  return (
    <Section title="By market" description="Profit and loss by market, the largest first.">
      {report.markets.length === 0 ? (
        <p className="text-sm text-muted-foreground">It traded in no market.</p>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Market</TableHead>
              <TableHead className="text-right">Trades</TableHead>
              <TableHead className="text-right">Bought</TableHead>
              <TableHead className="text-right">Realized</TableHead>
              <TableHead className="text-right">Unrealized</TableHead>
              <TableHead className="text-right">Fees</TableHead>
              <TableHead className="text-right">Profit or loss</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {report.markets.map((m) => (
              <TableRow key={m.marketId}>
                <TableCell className="max-w-80 truncate" title={m.question || m.marketId}>
                  {m.question || m.marketId}
                </TableCell>
                <TableCell className="text-right">
                  {m.trades}
                  {m.open > 0 && (
                    <span className="block text-xs text-muted-foreground">{m.open} open</span>
                  )}
                </TableCell>
                <TableCell className="text-right">{formatDollars(m.bought)}</TableCell>
                <TableCell className="text-right">{formatProfit(m.realized)}</TableCell>
                <TableCell className="text-right">{formatProfit(m.unrealized)}</TableCell>
                <TableCell className="text-right">{formatDollars(m.fees)}</TableCell>
                <TableCell className="text-right">{formatProfit(m.pnl)}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
    </Section>
  )
}

/** A datetime-local input's value, read as UTC; undefined for none. */
function fromInput(value: string): string | undefined {
  if (!value) return undefined

  const ms = Date.parse(`${value}:00Z`)

  return Number.isNaN(ms) ? undefined : new Date(ms).toISOString()
}

/** Its runs, narrowed by outcome and simulated time, each opening in the editor. */
export function RunsSection({
  workflowId,
  backtest,
  report,
  nameOf,
}: {
  workflowId: string
  backtest: Backtest
  report?: BacktestResults
  nameOf: (nodeId: string) => string
}) {
  const id = useId()
  const [outcome, setOutcome] = useState<RunOutcome | ''>('')
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')

  const filter: RunFilter = {
    outcome: outcome || undefined,
    from: fromInput(from),
    to: fromInput(to),
  }

  const runs = useBacktestRunPages(workflowId, backtest.id, filter)
  const items = runs.data?.pages.flatMap((p) => p.executions) ?? []
  const r = report?.runs

  return (
    <Section
      title="Runs"
      description={
        r
          ? `${r.total} runs: ${r.succeeded} succeeded, ${r.failed} failed, ${r.cancelled} cancelled. ${r.skipped} skipped a node set to skip in backtests, ${r.skippedNodes} times in all. Each opens on the canvas, as an execution does.`
          : 'Each opens on the canvas, as an execution does.'
      }
    >
      <div className="flex flex-wrap items-end gap-4">
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-outcome`}>Outcome</Label>
          <NativeSelect
            id={`${id}-outcome`}
            value={outcome}
            onChange={(e) => setOutcome(e.target.value as RunOutcome | '')}
          >
            <NativeSelectOption value="">Every run</NativeSelectOption>
            {(Object.keys(outcomeLabels) as RunOutcome[]).map((o) => (
              <NativeSelectOption key={o} value={o}>
                {outcomeLabels[o]}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </div>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-from`}>From (UTC, simulated)</Label>
          <Input
            id={`${id}-from`}
            type="datetime-local"
            value={from}
            onChange={(e) => setFrom(e.target.value)}
          />
        </div>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-to`}>To (UTC, simulated)</Label>
          <Input
            id={`${id}-to`}
            type="datetime-local"
            value={to}
            onChange={(e) => setTo(e.target.value)}
          />
        </div>
      </div>

      {runs.isError && <ErrorAlert error={runs.error} />}
      {runs.isSuccess && items.length === 0 && (
        <p className="text-sm text-muted-foreground">No runs like that.</p>
      )}

      {items.length > 0 && (
        <ul aria-label="Backtest runs" className="flex flex-col divide-y rounded-md border text-sm">
          {items.map((e) => (
            <li key={e.id}>
              <Link
                to={`/workflows/${workflowId}?run=${encodeURIComponent(e.id)}`}
                className="flex items-center gap-3 px-3 py-1.5 hover:bg-muted"
              >
                <ExecutionStatus status={e.status} />
                <span>{formatDateTime(e.startedAt)}</span>
                <span className="text-muted-foreground">started by {nameOf(e.triggeredBy)}</span>
                {e.error && <span className="truncate text-destructive">{e.error}</span>}
              </Link>
            </li>
          ))}
        </ul>
      )}

      {runs.hasNextPage && (
        <Button
          variant="outline"
          className="self-center"
          onClick={() => void runs.fetchNextPage()}
          disabled={runs.isFetchingNextPage}
        >
          Load more runs
        </Button>
      )}
    </Section>
  )
}

/** What its runs would have sent: counted by node, and each listed. */
export function SentSection({
  workflowId,
  backtest,
  report,
  nameOf,
}: {
  workflowId: string
  backtest: Backtest
  report: BacktestResults
  nameOf: (nodeId: string) => string
}) {
  const [filter, setFilter] = useState<SentFilter>()

  return (
    <Section
      title="Would have sent"
      description="Messages, webhooks, requests and dataset rows its runs kept instead of sending, counted by node."
    >
      {report.sent.length === 0 ? (
        <p className="text-sm text-muted-foreground">It would have sent nothing.</p>
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Node</TableHead>
              <TableHead>What</TableHead>
              <TableHead className="text-right">How many</TableHead>
              <TableHead>
                <span className="sr-only">List</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {report.sent.map((s) => (
              <TableRow key={`${s.nodeId}-${s.kind}`}>
                <TableCell>{nameOf(s.nodeId)}</TableCell>
                <TableCell>{sentLabels[s.kind]}</TableCell>
                <TableCell className="text-right">{s.count}</TableCell>
                <TableCell className="text-right">
                  <Button
                    variant="outline"
                    size="sm"
                    aria-pressed={filter?.node === s.nodeId && filter.kind === s.kind}
                    onClick={() => setFilter({ node: s.nodeId, kind: s.kind })}
                  >
                    List them
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}

      {filter && (
        <SentList workflowId={workflowId} backtest={backtest} filter={filter} nameOf={nameOf} />
      )}
    </Section>
  )
}

function SentList({
  workflowId,
  backtest,
  filter,
  nameOf,
}: {
  workflowId: string
  backtest: Backtest
  filter: SentFilter
  nameOf: (nodeId: string) => string
}) {
  const sent = useBacktestSent(workflowId, backtest.id, filter)
  const items = sent.data?.pages.flatMap((p) => p.items) ?? []

  return (
    <div className="flex flex-col gap-2">
      {sent.isError && <ErrorAlert error={sent.error} />}
      <ul
        aria-label={`What ${nameOf(filter.node ?? '')} would have sent`}
        className="flex flex-col gap-2"
      >
        {items.map((it, i) => (
          <li
            key={`${it.runId}-${i}`}
            className="flex flex-col gap-1 rounded-md border p-3 text-sm"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span>
                {formatDateTime(it.sent.at)}: {sentLabels[it.sent.kind]}
                {it.sent.to && <span className="text-muted-foreground"> to {it.sent.to}</span>}
              </span>
              <Link
                to={`/workflows/${workflowId}?run=${encodeURIComponent(it.runId)}`}
                className="text-xs underline-offset-4 hover:underline"
              >
                Open its run
              </Link>
            </div>
            {it.sent.payload !== undefined && (
              <pre className="max-h-40 overflow-auto rounded bg-muted p-2 text-xs whitespace-pre-wrap">
                {JSON.stringify(it.sent.payload, null, 2)}
              </pre>
            )}
          </li>
        ))}
      </ul>
      {sent.hasNextPage && (
        <Button
          variant="outline"
          className="self-center"
          onClick={() => void sent.fetchNextPage()}
          disabled={sent.isFetchingNextPage}
        >
          Load more
        </Button>
      )}
    </div>
  )
}

const tables: { table: BacktestTable; label: string }[] = [
  { table: 'trades', label: 'Trades' },
  { table: 'equity', label: 'Equity curve' },
  { table: 'orders', label: 'Orders' },
]

/** Its tables to download as CSV, and its trades or equity curve to save as a dataset. */
export function ExportsSection({
  workflowId,
  backtest,
  report,
}: {
  workflowId: string
  backtest: Backtest
  report: BacktestResults
}) {
  const id = useId()
  const save = useSaveBacktestDataset(workflowId, backtest.id)
  const [table, setTable] = useState<'trades' | 'equity'>('trades')
  const [name, setName] = useState(`backtest-${backtest.id.slice(-8)}-trades`)

  return (
    <Section
      title="Exports"
      description={`Each table as a CSV. The orders download has ${report.ordersKept} orders, payouts among them as orders of type SETTLE.`}
    >
      <div className="flex flex-wrap gap-2">
        {tables.map((t) => (
          <Button key={t.table} variant="outline" size="sm" asChild>
            <a href={csvURL(workflowId, backtest.id, t.table)} download>
              <Download />
              {t.label} (CSV)
            </a>
          </Button>
        ))}
      </div>

      <form
        aria-label="Save as a dataset"
        className="flex flex-wrap items-end gap-3"
        onSubmit={(e) => {
          e.preventDefault()
          save.mutate({ table, name: name.trim() })
        }}
      >
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-table`}>Save as a dataset</Label>
          <NativeSelect
            id={`${id}-table`}
            value={table}
            onChange={(e) => {
              const next = e.target.value as 'trades' | 'equity'
              setTable(next)
              setName((n) => n.replace(/-(trades|equity)$/, `-${next}`))
            }}
          >
            <NativeSelectOption value="trades">Its trades</NativeSelectOption>
            <NativeSelectOption value="equity">Its equity curve</NativeSelectOption>
          </NativeSelect>
        </div>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-name`}>Dataset name</Label>
          <Input
            id={`${id}-name`}
            value={name}
            onChange={(e) => setName(e.target.value)}
            className="w-64"
          />
        </div>
        <Button type="submit" size="sm" disabled={save.isPending || !name.trim()}>
          {save.isPending ? 'Saving…' : 'Save'}
        </Button>
      </form>

      {save.isSuccess && (
        <p role="status" className="text-sm">
          Saved as {save.data.name}, {save.data.rows} rows.{' '}
          <Link to="/data/datasets" className="underline underline-offset-4">
            Open your datasets
          </Link>
          . A notebook reads it by its name.
        </p>
      )}
      {save.isError && <ErrorAlert error={save.error} title="Not saved" />}
    </Section>
  )
}
