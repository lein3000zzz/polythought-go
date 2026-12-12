import { ArrowLeft, Info } from 'lucide-react'
import { Link, useSearchParams } from 'react-router'

import { type BacktestReport, useBacktestComparison } from '@/api/backtests'
import { EquityChart } from '@/components/EquityChart'
import { ErrorAlert } from '@/components/ErrorAlert'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { formatPercent, period, pricesEvery } from '@/features/backtests/labels'
import { FlagList, StatusBadge } from '@/features/backtests/parts'
import { Section } from '@/features/backtests/ReportSections'
import { formatDollars, formatProfit } from '@/lib/format'

type Row = { name: string; value: (r: BacktestReport) => string }

const rows: Row[] = [
  {
    name: 'Workflow',
    value: (r) => `${r.backtest.workflowName}, version ${r.backtest.workflowVersion}`,
  },
  { name: 'Period', value: (r) => period(r.backtest) },
  { name: 'Starting cash', value: (r) => formatDollars(r.backtest.cash) },
  {
    name: 'End equity',
    value: (r) => (r.backtest.summary ? formatDollars(r.backtest.summary.endEquity) : 'Not yet'),
  },
  {
    name: 'Profit or loss',
    value: (r) =>
      r.report
        ? formatProfit(r.report.pnl.total)
        : r.backtest.summary
          ? formatProfit(r.backtest.summary.pnl)
          : 'Not yet',
  },
  {
    name: 'Return',
    value: (r) => (r.report ? formatPercent(r.report.pnl.returnPercent) : 'Not yet'),
  },
  {
    name: 'Max drawdown',
    value: (r) =>
      r.report
        ? `${formatPercent(r.report.drawdown.percent)} (${formatDollars(r.report.drawdown.dollars)})`
        : 'Not yet',
  },
  {
    name: 'Win rate',
    value: (r) =>
      r.report
        ? `${formatPercent(r.report.tradeStats.winRatePercent)} of ${r.report.tradeStats.closed} closed`
        : 'Not yet',
  },
  {
    name: 'Open at the end',
    value: (r) => (r.report ? String(r.report.tradeStats.open) : 'Not yet'),
  },
  { name: 'Fees', value: (r) => (r.report ? formatDollars(r.report.pnl.fees) : 'Not yet') },
  {
    name: 'Most held at once',
    value: (r) =>
      r.report ? `${formatPercent(r.report.exposure.percent)} of the cash` : 'Not yet',
  },
  {
    name: 'Runs',
    value: (r) => (r.backtest.summary ? String(r.backtest.summary.runs) : 'Not yet'),
  },
  {
    name: 'Prices every',
    value: (r) => (r.backtest.summary ? pricesEvery(r.backtest.summary.grainSeconds) : 'Not yet'),
  },
]

/**
 * Two backtests side by side: their key numbers, both equity curves on one chart as
 * returns on their own starting cash, their flags, and what they differ in. Curves of
 * one period share its times; of two, each is drawn from its own start.
 */
export function BacktestComparePage() {
  const [params] = useSearchParams()
  const a = params.get('a') ?? ''
  const b = params.get('b') ?? ''
  const q = useBacktestComparison(a, b)

  return (
    <div className="mx-auto flex max-w-6xl flex-col gap-8 p-6">
      <div className="flex items-start gap-2">
        <Button asChild variant="ghost" size="icon-sm" aria-label="Back to the backtests">
          <Link to="/backtests">
            <ArrowLeft />
          </Link>
        </Button>
        <div className="flex flex-col gap-1">
          <h1 className="font-heading text-xl font-semibold">Compare backtests</h1>
          <p className="text-sm text-muted-foreground">
            Two backtests side by side, their curves as returns on their own starting cash.
          </p>
        </div>
      </div>

      {(!a || !b) && (
        <p className="text-sm text-muted-foreground">
          Pick two backtests: open one&apos;s report, and use Compare with.
        </p>
      )}
      {q.isPending && a && b && <Skeleton className="h-96" />}
      {q.isError && <ErrorAlert error={q.error} onRetry={() => void q.refetch()} />}
      {q.data && <Compared a={q.data.a} b={q.data.b} differences={q.data.differences} />}
    </div>
  )
}

function Compared({
  a,
  b,
  differences,
}: {
  a: BacktestReport
  b: BacktestReport
  differences: { kind: string; text: string }[]
}) {
  const samePeriod = a.backtest.from === b.backtest.from && a.backtest.to === b.backtest.to
  const name = (r: BacktestReport, letter: string) =>
    `${letter}: ${r.backtest.workflowName}, v${r.backtest.workflowVersion}`

  const line = (r: BacktestReport) => {
    const start = Date.parse(r.backtest.from) / 1000

    return r.equity.map((p) => ({
      x: Date.parse(p.at) / 1000 - (samePeriod ? 0 : start),
      y: (Number(p.normalized) - 1) * 100,
    }))
  }

  const last = (r: BacktestReport) => r.equity.at(-1)
  const ends = [a, b]
    .map((r, i) => {
      const p = last(r)
      return p
        ? `${i === 0 ? 'A' : 'B'} ends at ${formatPercent(String((Number(p.normalized) - 1) * 100))}`
        : undefined
    })
    .filter(Boolean)
    .join(', ')

  return (
    <>
      {differences.length > 0 && (
        <Alert>
          <Info />
          <AlertTitle>They differ in more than their results</AlertTitle>
          <AlertDescription>
            <ul className="list-disc pl-4">
              {differences.map((d) => (
                <li key={d.kind}>{d.text}</li>
              ))}
            </ul>
          </AlertDescription>
        </Alert>
      )}

      <Section title="Key numbers">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>
                <span className="sr-only">Number</span>
              </TableHead>
              {[a, b].map((r, i) => (
                <TableHead key={r.backtest.id}>
                  <Link
                    to={`/workflows/${r.backtest.workflowId}/backtests/${r.backtest.id}`}
                    className="underline-offset-4 hover:underline"
                  >
                    {i === 0 ? 'A' : 'B'}
                  </Link>{' '}
                  <StatusBadge status={r.backtest.status} />
                </TableHead>
              ))}
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.map((row) => (
              <TableRow key={row.name}>
                <TableHead scope="row" className="font-normal text-muted-foreground">
                  {row.name}
                </TableHead>
                <TableCell>{row.value(a)}</TableCell>
                <TableCell>{row.value(b)}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </Section>

      <Section
        title="Equity curves"
        description={
          samePeriod
            ? 'Each as a return on its own starting cash, over their one period.'
            : 'Each as a return on its own starting cash, from its own start: their periods differ.'
        }
      >
        <EquityChart
          label="Equity curves, as returns"
          summary={ends ? `${ends}.` : 'No points yet.'}
          x={samePeriod ? 'time' : 'elapsed'}
          unit="percent"
          series={[
            { label: name(a, 'A'), points: line(a) },
            { label: name(b, 'B'), points: line(b), dashed: true },
          ]}
        />
      </Section>

      <div className="grid gap-6 md:grid-cols-2">
        {[a, b].map((r, i) => (
          <Section key={r.backtest.id} title={`Flags of ${i === 0 ? 'A' : 'B'}`}>
            <FlagList flags={r.backtest.summary?.flags ?? []} />
          </Section>
        ))}
      </div>
    </>
  )
}
