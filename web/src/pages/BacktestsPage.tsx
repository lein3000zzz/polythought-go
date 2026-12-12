import { ArrowLeft } from 'lucide-react'
import { Link, useParams } from 'react-router'

import { type Backtest, useAllBacktests, useWorkflowBacktests } from '@/api/backtests'
import { useWorkflow } from '@/api/workflows'
import { ErrorAlert } from '@/components/ErrorAlert'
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
import { period } from '@/features/backtests/labels'
import { StatusBadge } from '@/features/backtests/parts'
import { formatDateTime, formatDollars, formatProfit } from '@/lib/format'

/**
 * Your backtests: every workflow's at /backtests, or one workflow's under it. Each opens
 * its report; one that waits or runs is read again until it ends.
 */
export function BacktestsPage() {
  const { id } = useParams()

  return id ? <WorkflowBacktests workflowId={id} /> : <AllBacktests />
}

function AllBacktests() {
  const list = useAllBacktests()

  return (
    <Page
      title="Backtests"
      description="Every backtest of yours, of every workflow, the newest first. Start one from a workflow's editor, with Backtest."
      list={list}
      showWorkflow
    />
  )
}

function WorkflowBacktests({ workflowId }: { workflowId: string }) {
  const list = useWorkflowBacktests(workflowId)
  const workflow = useWorkflow(workflowId)

  return (
    <Page
      title={workflow.data ? `Backtests of ${workflow.data.name}` : 'Backtests'}
      description="This workflow's backtests, the newest first. Start one from its editor, with Backtest."
      back={{ to: `/workflows/${workflowId}`, label: 'Back to the workflow' }}
      more={{ to: '/backtests', label: 'Every workflow' }}
      list={list}
    />
  )
}

type PageProps = {
  title: string
  description: string
  back?: { to: string; label: string }
  more?: { to: string; label: string }
  showWorkflow?: boolean
  list: ReturnType<typeof useAllBacktests>
}

function Page({ title, description, back, more, showWorkflow, list }: PageProps) {
  const items = list.data?.pages.flatMap((p) => p.backtests) ?? []

  return (
    <div className="mx-auto flex max-w-6xl flex-col gap-6 p-6">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div className="flex items-start gap-2">
          {back && (
            <Button asChild variant="ghost" size="icon-sm" aria-label={back.label}>
              <Link to={back.to}>
                <ArrowLeft />
              </Link>
            </Button>
          )}
          <div className="flex flex-col gap-1">
            <h1 className="font-heading text-xl font-semibold">{title}</h1>
            <p className="text-sm text-muted-foreground">{description}</p>
          </div>
        </div>
        {more && (
          <Button asChild variant="outline" size="sm">
            <Link to={more.to}>{more.label}</Link>
          </Button>
        )}
      </div>

      {list.isPending && <Skeleton className="h-48" />}
      {list.isError && <ErrorAlert error={list.error} onRetry={() => void list.refetch()} />}
      {list.isSuccess && items.length === 0 && (
        <p className="rounded-lg border border-dashed p-8 text-center text-sm text-muted-foreground">
          No backtests yet.
        </p>
      )}

      {items.length > 0 && (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Status</TableHead>
              {showWorkflow && <TableHead>Workflow</TableHead>}
              <TableHead>Period</TableHead>
              <TableHead className="text-right">Starting cash</TableHead>
              <TableHead className="text-right">Profit or loss</TableHead>
              <TableHead>Asked for</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {items.map((b) => (
              <Row key={b.id} backtest={b} showWorkflow={showWorkflow} />
            ))}
          </TableBody>
        </Table>
      )}

      {list.hasNextPage && (
        <Button
          variant="outline"
          className="self-center"
          onClick={() => void list.fetchNextPage()}
          disabled={list.isFetchingNextPage}
        >
          Load more
        </Button>
      )}
    </div>
  )
}

function Row({ backtest: b, showWorkflow }: { backtest: Backtest; showWorkflow?: boolean }) {
  const report = `/workflows/${b.workflowId}/backtests/${b.id}`

  return (
    <TableRow>
      <TableCell>
        <StatusBadge status={b.status} />
      </TableCell>
      {showWorkflow && (
        <TableCell>
          <Link
            to={`/workflows/${b.workflowId}/backtests`}
            className="underline-offset-4 hover:underline"
          >
            {b.workflowName || 'A workflow'}
          </Link>
          <span className="block text-xs text-muted-foreground">version {b.workflowVersion}</span>
        </TableCell>
      )}
      <TableCell>
        <Link to={report} className="font-medium underline-offset-4 hover:underline">
          {period(b)}
        </Link>
      </TableCell>
      <TableCell className="text-right">{formatDollars(b.cash)}</TableCell>
      <TableCell className="text-right">
        {b.summary ? formatProfit(b.summary.pnl) : 'Not yet'}
        {b.status === 'running' && (
          <span className="block text-xs text-muted-foreground">so far, {b.progress.percent}%</span>
        )}
      </TableCell>
      <TableCell className="whitespace-nowrap">{formatDateTime(b.createdAt)}</TableCell>
    </TableRow>
  )
}
