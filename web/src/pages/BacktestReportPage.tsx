import { ArrowLeft } from 'lucide-react'
import { useId } from 'react'
import { Link, useNavigate, useParams } from 'react-router'

import { type Backtest, going, useAllBacktests, useBacktestReport } from '@/api/backtests'
import { useWorkflow } from '@/api/workflows'
import { ErrorAlert } from '@/components/ErrorAlert'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Skeleton } from '@/components/ui/skeleton'
import { formatPercent, period, pricesEvery } from '@/features/backtests/labels'
import { Fact, FlagList, StatusBadge } from '@/features/backtests/parts'
import {
  DrawdownSection,
  EquitySection,
  ExportsSection,
  MarketsSection,
  RunsSection,
  Section,
  SentSection,
  TradesSection,
} from '@/features/backtests/ReportSections'
import { formatDateTime, formatDollars, formatProfit } from '@/lib/format'

/**
 * A backtest's report: what it came to, its equity curve and drawdown, its trades and
 * markets, where it was not true to the past, what it would have sent, and its runs, with
 * its tables to download and a backtest to compare it with. While it waits or runs, it is
 * read again every two seconds; the report comes once it ends.
 */
export function BacktestReportPage() {
  const { id = '', bid = '' } = useParams()
  const q = useBacktestReport(id, bid)
  const workflow = useWorkflow(id)

  const nameOf = (nodeId: string) => {
    const n = workflow.data?.nodes.find((x) => x.id === nodeId)
    return n?.name || nodeId
  }

  if (q.isPending) {
    return (
      <div className="p-6">
        <Skeleton className="h-96" />
      </div>
    )
  }

  if (q.isError) {
    return (
      <div className="p-6">
        <ErrorAlert error={q.error} onRetry={() => void q.refetch()} />
      </div>
    )
  }

  const { backtest: b, report, equity } = q.data
  const s = b.summary

  return (
    <div className="mx-auto flex max-w-6xl flex-col gap-8 p-6">
      <header className="flex flex-col gap-3">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="flex items-start gap-2">
            <Button asChild variant="ghost" size="icon-sm" aria-label="Back to the backtests">
              <Link to={`/workflows/${id}/backtests`}>
                <ArrowLeft />
              </Link>
            </Button>
            <div className="flex flex-col gap-1">
              <h1 className="font-heading text-xl font-semibold">
                Backtest of {b.workflowName || 'a workflow'}
              </h1>
              <p className="flex flex-wrap items-center gap-2 text-sm text-muted-foreground">
                <StatusBadge status={b.status} />
                <span>
                  {period(b)}, version {b.workflowVersion}, starting with {formatDollars(b.cash)}
                </span>
              </p>
            </div>
          </div>
          <div className="flex flex-wrap items-end gap-2">
            <Button asChild variant="outline" size="sm">
              <Link to={`/workflows/${id}`}>Open the workflow</Link>
            </Button>
            <CompareWith backtest={b} />
          </div>
        </div>

        {going(b) && <Progress backtest={b} />}
        {b.error && (
          <p role={b.status === 'failed' ? 'alert' : 'status'} className="text-sm">
            {b.error}
          </p>
        )}
        {s?.stopped && (
          <p role="status" className="text-sm">
            {s.stopped}
          </p>
        )}
      </header>

      {s && (
        <section aria-label="Headline numbers">
          <dl className="grid grid-cols-2 gap-x-6 gap-y-3 sm:grid-cols-4">
            <Fact name="End equity" value={formatDollars(s.endEquity)} />
            <Fact
              name="Profit or loss"
              value={formatProfit(report?.pnl.total ?? s.pnl)}
              note={report && `${formatPercent(report.pnl.returnPercent)} of the starting cash`}
            />
            {report && (
              <>
                <Fact name="Realized" value={formatProfit(report.pnl.realized)} />
                <Fact name="Unrealized at the end" value={formatProfit(report.pnl.unrealized)} />
                <Fact name="Fees" value={formatDollars(report.pnl.fees)} />
                <Fact
                  name="Max drawdown"
                  value={formatDollars(report.drawdown.dollars)}
                  note={`${formatPercent(report.drawdown.percent)} of its high`}
                />
                <Fact
                  name="Win rate"
                  value={formatPercent(report.tradeStats.winRatePercent)}
                  note={`${report.tradeStats.wins} of ${report.tradeStats.closed} closed trades`}
                />
                <Fact
                  name="Trades"
                  value={String(report.tradeStats.closed + report.tradeStats.open)}
                  note={`${report.tradeStats.open} open at the end`}
                />
                <Fact
                  name="Most held at once"
                  value={formatDollars(report.exposure.dollars)}
                  note={
                    report.exposure.at
                      ? `${formatPercent(report.exposure.percent)} of the cash, at cost, on ${formatDateTime(report.exposure.at)}`
                      : undefined
                  }
                />
              </>
            )}
            <Fact name="Runs" value={String(s.runs)} />
            <Fact
              name="Orders"
              value={String(s.orders)}
              note={`${s.fills} fills, ${s.payouts} payouts`}
            />
            <Fact name="Prices every" value={pricesEvery(s.grainSeconds)} />
          </dl>
        </section>
      )}

      <EquitySection equity={equity} report={report} backtest={b} />

      {!report && b.status !== 'failed' && b.status !== 'cancelled' && (
        <p className="text-sm text-muted-foreground">
          The drawdown, trades, markets and exports come once it ends.
        </p>
      )}

      {report && (
        <>
          <DrawdownSection report={report} />
          <TradesSection report={report} />
          <MarketsSection report={report} />
          <Section
            title="Approximations"
            description={`Where it could not be wholly true to the past. It went by prices ${grainText(report.approximations.grainSeconds)}.`}
          >
            <FlagList flags={report.approximations.flags} nameOf={nameOf} />
          </Section>
          <SentSection workflowId={id} backtest={b} report={report} nameOf={nameOf} />
        </>
      )}

      {b.status !== 'queued' && (
        <RunsSection workflowId={id} backtest={b} report={report} nameOf={nameOf} />
      )}

      {report && <ExportsSection workflowId={id} backtest={b} report={report} />}
    </div>
  )
}

function grainText(seconds: number): string {
  return `every ${pricesEvery(seconds)}`
}

function Progress({ backtest: b }: { backtest: Backtest }) {
  return (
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
  )
}

/** A picker of another of the user's backtests, this workflow's first, to compare with. */
function CompareWith({ backtest: b }: { backtest: Backtest }) {
  const id = useId()
  const navigate = useNavigate()
  const all = useAllBacktests()

  const others = (all.data?.pages.flatMap((p) => p.backtests) ?? []).filter((o) => o.id !== b.id)
  const mine = others.filter((o) => o.workflowId === b.workflowId)
  const rest = others.filter((o) => o.workflowId !== b.workflowId)

  if (others.length === 0) return null

  return (
    <div className="flex flex-col gap-1">
      <Label htmlFor={id} className="text-xs">
        Compare with
      </Label>
      <NativeSelect
        id={id}
        size="sm"
        value=""
        onChange={(e) =>
          e.target.value &&
          void navigate(
            `/backtests/compare?a=${encodeURIComponent(b.id)}&b=${encodeURIComponent(e.target.value)}`,
          )
        }
      >
        <NativeSelectOption value="">Pick a backtest</NativeSelectOption>
        {mine.length > 0 && (
          <optgroup label="This workflow">
            {mine.map((o) => (
              <NativeSelectOption key={o.id} value={o.id}>
                {`Version ${o.workflowVersion}: ${period(o)}`}
              </NativeSelectOption>
            ))}
          </optgroup>
        )}
        {rest.length > 0 && (
          <optgroup label="Other workflows">
            {rest.map((o) => (
              <NativeSelectOption key={o.id} value={o.id}>
                {`${o.workflowName}: ${period(o)}`}
              </NativeSelectOption>
            ))}
          </optgroup>
        )}
      </NativeSelect>
    </div>
  )
}
