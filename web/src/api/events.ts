import { useQueryClient, type QueryClient } from '@tanstack/react-query'
import { useEffect } from 'react'

import type { Schemas } from './client'
import { keys } from './keys'

export type ExecutionEvent = Schemas['ExecutionEvent']
export type WorkflowEvent = Schemas['WorkflowEvent']
export type OrderEvent = Schemas['OrderEvent']

// How long to wait before opening a stream the server refused, for instance after the
// session ended or with too many tabs open. Dropped streams the browser retries itself.
const reopenAfter = 15_000

/**
 * Listens to the server's event stream while mounted and folds what it says into the
 * cache: every execution that finished or waits, so open execution lists update as runs
 * happen; and held actions, the kill switch, workflows switched and orders, so what shows
 * them is looked at again.
 */
export function useLiveEvents() {
  const queryClient = useQueryClient()

  useEffect(() => {
    let source: EventSource | undefined
    let reopen: ReturnType<typeof setTimeout> | undefined
    let stopped = false
    let opened = false

    const data = <T>(e: Event) => JSON.parse((e as MessageEvent<string>).data) as T

    const open = () => {
      source = new EventSource('/api/v1/events')

      // The server keeps no events for a stream that is down, and drops some for one that
      // falls behind: once it is open again, what they change is looked at again.
      source.addEventListener('open', () => {
        if (opened) caughtUp(queryClient)
        opened = true
      })
      source.addEventListener('execution', (e) => {
        applyExecution(queryClient, data<ExecutionEvent>(e))
      })
      source.addEventListener('confirmation', () => {
        void queryClient.invalidateQueries({ queryKey: keys.confirmations })
      })
      source.addEventListener('kill_switch', () => {
        void queryClient.invalidateQueries({ queryKey: keys.me })
      })
      source.addEventListener('workflow', (e) => {
        applyWorkflow(queryClient, data<WorkflowEvent>(e))
      })
      source.addEventListener('order', (e) => {
        applyOrder(queryClient, data<OrderEvent>(e))
      })

      source.addEventListener('error', () => {
        if (source?.readyState !== EventSource.CLOSED || stopped) return

        // A refusal may mean the session ended: asking who is signed in finds out.
        void queryClient.invalidateQueries({ queryKey: keys.me })
        reopen = setTimeout(open, reopenAfter)
      })
    }

    open()

    return () => {
      stopped = true
      clearTimeout(reopen)
      source?.close()
    }
  }, [queryClient])
}

/**
 * What the stream says may have changed while it was down: held actions, the kill switch,
 * and workflows, with their executions and orders. Only what shows is fetched again.
 */
export function caughtUp(queryClient: QueryClient) {
  void queryClient.invalidateQueries({ queryKey: keys.confirmations })
  void queryClient.invalidateQueries({ queryKey: keys.me })
  void queryClient.invalidateQueries({ queryKey: keys.workflows })
}

/** A workflow switched on or off, held off or released: its list, its page and its history. */
export function applyWorkflow(queryClient: QueryClient, { workflowId }: WorkflowEvent) {
  void queryClient.invalidateQueries({ queryKey: keys.workflowList })
  void queryClient.invalidateQueries({ queryKey: keys.workflow(workflowId) })
  void queryClient.invalidateQueries({ queryKey: keys.trading(workflowId) })
}

// A busy workflow places many orders at once: what shows them is looked at once a second
// at most.
const orderSettle = 1_000
const ordersDue = new Map<string, ReturnType<typeof setTimeout>>()

/** An order placed or changed: its workflow's trading, and the live orders' log. */
export function applyOrder(queryClient: QueryClient, { workflowId }: OrderEvent) {
  if (ordersDue.has(workflowId)) return

  ordersDue.set(
    workflowId,
    setTimeout(() => {
      ordersDue.delete(workflowId)
      void queryClient.invalidateQueries({ queryKey: keys.trading(workflowId) })
      void queryClient.invalidateQueries({ queryKey: ['workflows', 'live-orders'] })
    }, orderSettle),
  )
}

/** The number of executions an execution list keeps, matching what it fetches. */
export const executionListSize = 20

/**
 * Puts an execution that finished, or started or stopped waiting, where the cache would
 * show it: in its workflow's list, if that list is loaded, at the top when new; and as the
 * execution itself. A cached copy that changed is fetched again rather than replaced, as
 * the server's has the item samples a manual run keeps.
 */
export function applyExecution(
  queryClient: QueryClient,
  { workflowId, execution }: ExecutionEvent,
) {
  queryClient.setQueryData<Schemas['Execution'][]>(keys.executions(workflowId), (list) => {
    if (!list) return list
    if (list.some((e) => e.id === execution.id)) {
      return list.map((e) => (e.id === execution.id ? execution : e))
    }

    return [execution, ...list].slice(0, executionListSize)
  })

  const detail = keys.execution(workflowId, execution.id)
  const cached = queryClient.getQueryData<Schemas['Execution']>(detail)

  if (cached === undefined) {
    queryClient.setQueryData(detail, execution)
  } else if (cached.status !== execution.status) {
    void queryClient.invalidateQueries({ queryKey: detail })
  }
}
