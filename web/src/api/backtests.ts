import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { api, call, type Schemas } from './client'
import { keys } from './keys'

export type Backtest = Schemas['Backtest']
export type BacktestRequest = Schemas['BacktestRequest']
export type BacktestFlag = Schemas['BacktestFlag']

/** A backtest still waiting its turn or running. */
export function going(b: Backtest | undefined): boolean {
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
