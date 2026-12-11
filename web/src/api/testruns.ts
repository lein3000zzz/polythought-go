import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { api, call, type Schemas } from './client'
import { executionListSize } from './events'
import { keys } from './keys'

export type TestRun = Schemas['TestRun']
export type TestRunRequest = Schemas['TestRunRequest']
export type TestTrade = Schemas['TestTrade']
export type SentItem = Schemas['SentItem']

/**
 * Runs the workflow once as a test, which changes nothing real: the draft given, from one
 * of its triggers with an item. It waits for the result.
 */
export function useTestRun(workflowId: string) {
  const queryClient = useQueryClient()

  return useMutation({
    mutationFn: (body: TestRunRequest) =>
      call(api.POST('/workflows/{id}/test-runs', { params: { path: { id: workflowId } }, body })),
    onSuccess: (execution) => {
      queryClient.setQueryData(keys.execution(workflowId, execution.id), execution)
      void queryClient.invalidateQueries({ queryKey: keys.testRuns(workflowId) })
    },
  })
}

/** The workflow's latest test runs, newest first, kept apart from its executions. */
export function useTestRuns(workflowId: string, enabled = true) {
  return useQuery({
    queryKey: keys.testRuns(workflowId),
    queryFn: async () =>
      (
        await call(
          api.GET('/workflows/{id}/test-runs', {
            params: { path: { id: workflowId }, query: { limit: executionListSize } },
          }),
        )
      ).executions,
    enabled,
  })
}

/**
 * The recent trades of the traders a Wallet activity trigger of the draft follows, newest
 * first, to pick one to replay. settings tells the trigger's settings apart, so a change
 * to its traders reads them again.
 */
export function useTestTrades(
  workflowId: string,
  workflow: Schemas['WorkflowDefinition'],
  trigger: string,
  settings: string,
  enabled = true,
) {
  return useQuery({
    queryKey: keys.testTrades(workflowId, trigger, settings),
    queryFn: async () =>
      (
        await call(
          api.POST('/workflows/{id}/test-runs/trades', {
            params: { path: { id: workflowId } },
            body: { workflow, trigger },
          }),
        )
      ).trades,
    enabled,
    retry: false,
    staleTime: 30_000,
  })
}
