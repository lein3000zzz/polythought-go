import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { api, call, type Schemas } from './client'
import { keys } from './keys'

export type Backtest = Schemas['Backtest']
export type BacktestRequest = Schemas['BacktestRequest']
export type BacktestFlag = Schemas['BacktestFlag']
export type BacktestReport = Schemas['BacktestReport']
export type BacktestResults = Schemas['BacktestResults']
export type BacktestComparison = Schemas['BacktestComparison']
export type EquityPoint = Schemas['BacktestEquityPoint']
export type BacktestSentItem = Schemas['BacktestSentItem']

/** A backtest's tables, each a CSV to download. */
export type BacktestTable = 'trades' | 'equity' | 'orders'

/** How a backtest's run ended, to list those runs. */
export type RunOutcome = 'succeeded' | 'failed' | 'cancelled' | 'skipped'

/** What a backtest's runs are narrowed to: an outcome, and a span of simulated time. */
export type RunFilter = { outcome?: RunOutcome; from?: string; to?: string }

/** What a backtest's "would have sent" is narrowed to: a node, and a kind. */
export type SentFilter = { node?: string; kind?: Schemas['SentItem']['kind'] }

/** A backtest still waiting its turn or running. */
export function going(b: Pick<Backtest, 'status'> | undefined): boolean {
  return b?.status === 'queued' || b?.status === 'running'
}

/** How often a backtest that is going is read again. */
const pollEvery = 2_000

/** The workflow's backtests, newest first. */
export function useBacktests(workflowId: string, enabled = true) {
  return useQuery({
    queryKey: keys.backtests(workflowId),
    queryFn: async () =>
      (
        await call(
          api.GET('/workflows/{id}/backtests', {
            params: { path: { id: workflowId }, query: { limit: 10 } },
          }),
        )
      ).backtests,
    enabled,
  })
}

/** One backtest, read again every two seconds while it waits or runs. */
export function useBacktest(workflowId: string, id: string | undefined) {
  return useQuery({
    queryKey: keys.backtest(workflowId, id ?? ''),
    queryFn: () =>
      call(
        api.GET('/workflows/{id}/backtests/{bid}', {
          params: { path: { id: workflowId, bid: id! } },
        }),
      ),
    enabled: id !== undefined,
    refetchInterval: (query) => (going(query.state.data) ? pollEvery : false),
  })
}

/** Starts a backtest of the workflow as saved: it is queued, and runs in the background. */
export function useStartBacktest(workflowId: string) {
  const queryClient = useQueryClient()

  return useMutation({
    mutationFn: (body: BacktestRequest) =>
      call(api.POST('/workflows/{id}/backtests', { params: { path: { id: workflowId } }, body })),
    onSuccess: (b) => {
      queryClient.setQueryData(keys.backtest(workflowId, b.id), b)
      void queryClient.invalidateQueries({ queryKey: keys.backtests(workflowId) })
    },
  })
}

/** Cancels a backtest that waits or runs. */
export function useCancelBacktest(workflowId: string) {
  const queryClient = useQueryClient()

  return useMutation({
    mutationFn: (id: string) =>
      call(
        api.POST('/workflows/{id}/backtests/{bid}/cancel', {
          params: { path: { id: workflowId, bid: id } },
        }),
      ),
    onSuccess: (b) => {
      queryClient.setQueryData(keys.backtest(workflowId, b.id), b)
      void queryClient.invalidateQueries({ queryKey: keys.backtests(workflowId) })
    },
  })
}

/** A backtest's latest runs, newest first, as executions. */
export function useBacktestRuns(workflowId: string, id: string | undefined, enabled = true) {
  return useQuery({
    queryKey: keys.backtestRuns(workflowId, id ?? ''),
    queryFn: async () =>
      (
        await call(
          api.GET('/workflows/{id}/backtests/{bid}/runs', {
            params: { path: { id: workflowId, bid: id! }, query: { limit: 50 } },
          }),
        )
      ).executions,
    enabled: enabled && id !== undefined,
  })
}

const pageSize = 50

/** Every backtest of the user's, of every workflow, newest first. */
export function useAllBacktests() {
  return useInfiniteQuery({
    queryKey: keys.allBacktests,
    queryFn: ({ pageParam }) =>
      call(
        api.GET('/backtests', {
          params: { query: { limit: pageSize, cursor: pageParam || undefined } },
        }),
      ),
    initialPageParam: '',
    getNextPageParam: (page) => page.nextCursor || undefined,
    // Read again while one of them waits or runs, as each moves on.
    refetchInterval: (query) =>
      query.state.data?.pages.some((p) => p.backtests.some(going)) ? pollEvery : false,
  })
}

/** A workflow's backtests, newest first, a page at a time. */
export function useWorkflowBacktests(workflowId: string) {
  return useInfiniteQuery({
    queryKey: [...keys.backtests(workflowId), 'pages'],
    queryFn: ({ pageParam }) =>
      call(
        api.GET('/workflows/{id}/backtests', {
          params: {
            path: { id: workflowId },
            query: { limit: pageSize, cursor: pageParam || undefined },
          },
        }),
      ),
    initialPageParam: '',
    getNextPageParam: (page) => page.nextCursor || undefined,
    refetchInterval: (query) =>
      query.state.data?.pages.some((p) => p.backtests.some(going)) ? pollEvery : false,
  })
}

/**
 * A backtest's report and equity curve, read again every two seconds while it waits or
 * runs: its report comes once it ended.
 */
export function useBacktestReport(workflowId: string, id: string) {
  return useQuery({
    queryKey: keys.backtestReport(workflowId, id),
    queryFn: () =>
      call(
        api.GET('/workflows/{id}/backtests/{bid}/report', {
          params: { path: { id: workflowId, bid: id } },
        }),
      ),
    refetchInterval: (query) => (going(query.state.data?.backtest) ? pollEvery : false),
  })
}

/**
 * A backtest's runs that the filter keeps, newest first, a page at a time: read again
 * while it waits or runs, and once more as its status changes.
 */
export function useBacktestRunPages(
  workflowId: string,
  b: Pick<Backtest, 'id' | 'status'>,
  filter: RunFilter,
) {
  const id = b.id

  return useInfiniteQuery({
    queryKey: [...keys.backtestRunPage(workflowId, id, filter), b.status],
    queryFn: ({ pageParam }) =>
      call(
        api.GET('/workflows/{id}/backtests/{bid}/runs', {
          params: {
            path: { id: workflowId, bid: id },
            query: { ...filter, limit: pageSize, cursor: pageParam || undefined },
          },
        }),
      ),
    initialPageParam: '',
    getNextPageParam: (page) => page.nextCursor || undefined,
    refetchInterval: going(b) ? pollEvery : false,
  })
}

/** What a backtest's runs would have sent that the filter keeps, oldest first. */
export function useBacktestSent(workflowId: string, id: string, filter: SentFilter) {
  return useInfiniteQuery({
    queryKey: keys.backtestSent(workflowId, id, filter),
    queryFn: ({ pageParam }) =>
      call(
        api.GET('/workflows/{id}/backtests/{bid}/sent', {
          params: {
            path: { id: workflowId, bid: id },
            query: { ...filter, limit: pageSize, cursor: pageParam || undefined },
          },
        }),
      ),
    initialPageParam: '',
    getNextPageParam: (page) => page.nextCursor || undefined,
  })
}

/** Where one of a backtest's tables downloads, as CSV. */
export function csvURL(workflowId: string, id: string, table: BacktestTable): string {
  const path = [workflowId, id, table].map(encodeURIComponent)

  return `/api/v1/workflows/${path[0]}/backtests/${path[1]}/csv/${path[2]}`
}

/** Saves a backtest's trades or equity curve as a new dataset of the user's. */
export function useSaveBacktestDataset(workflowId: string, id: string) {
  const queryClient = useQueryClient()

  return useMutation({
    mutationFn: (body: Schemas['BacktestDatasetRequest']) =>
      call(
        api.POST('/workflows/{id}/backtests/{bid}/dataset', {
          params: { path: { id: workflowId, bid: id } },
          body,
        }),
      ),
    // The datasets' own key: what refreshes the Datasets page.
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: ['datasets'] }),
  })
}

/** Two backtests side by side, read again while either waits or runs. */
export function useBacktestComparison(a: string, b: string) {
  return useQuery({
    queryKey: keys.backtestComparison(a, b),
    queryFn: () => call(api.GET('/backtests/compare', { params: { query: { a, b } } })),
    enabled: a !== '' && b !== '',
    refetchInterval: (query) =>
      going(query.state.data?.a.backtest) || going(query.state.data?.b.backtest)
        ? pollEvery
        : false,
  })
}
