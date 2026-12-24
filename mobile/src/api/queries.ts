import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { useAccountManager } from '@/accounts/AccountsProvider'
import { phoneZone } from '@/lib/zone'

import { useAccountData, useApi } from './AccountData'
import { call, type Api, type Schemas } from './client'
import { ApiError } from './errors'
import { keys } from './keys'
import { checkServer, IncompatibleServerError } from './version'

/**
 * How often a page's data is fetched again while it shows, besides after the server's
 * events: so data older than this says something is wrong (offline/freshness.ts).
 */
const every = 60_000

/** The user signed in, with their kill switch. */
export function useMe() {
  const { account, api } = useAccountData()
  const manager = useAccountManager()

  return useQuery({
    queryKey: keys.me,
    queryFn: async () => {
      const me = await call(api.GET('/me'))
      // An account whose sign-in could not ask who it is gets its name here.
      manager.identify(account.id, me).catch(() => undefined)
      return me
    },
    refetchInterval: every,
  })
}

/**
 * The stats, today being the phone's day. A zone the server does not know, as when the
 * phone's list is newer, leaves it at UTC, which the answer says.
 */
async function statsToday(api: Api): Promise<Schemas['WorkflowsOverview']> {
  const tz = phoneZone()
  try {
    return await call(api.GET('/workflows/stats', { params: { query: tz ? { tz } : {} } }))
  } catch (e) {
    if (!tz || !(e instanceof ApiError && e.code === 'invalid_input')) throw e
    return call(api.GET('/workflows/stats'))
  }
}

/** How the workflows are doing: totals on paper and live, today and in all, and each workflow. */
export function useStats() {
  const api = useApi()
  return useQuery({
    queryKey: keys.stats,
    queryFn: () => statsToday(api),
    refetchInterval: every,
  })
}

/** Held actions waiting for the user. */
export function usePendingConfirmations() {
  const api = useApi()
  return useQuery({
    queryKey: keys.confirmations,
    queryFn: () => call(api.GET('/me/confirmations')),
    refetchInterval: every,
    select: (d) => d.confirmations.filter((c) => c.status === 'pending'),
  })
}

/** The server's version, which the app checks it can work with. */
export function useServerVersion() {
  const { account, session } = useAccountData()
  return useQuery({
    queryKey: keys.version,
    queryFn: () => checkServer(account.server, (url, init) => session.request(url, init)),
    staleTime: 60 * 60_000,
    // A server the app cannot work with stays so.
    retry: (failures, error) => failures < 2 && !(error instanceof IncompatibleServerError),
  })
}

/** A workflow as the stats have it: its name, whether it is on, its mode and last run. */
export function useWorkflowStats(id: string) {
  const stats = useStats()
  return { ...stats, data: stats.data?.workflows.find((w) => w.id === id) }
}

/** How a workflow trades: its mode, and how many live orders it has resting. */
export function useTradingSetup(id: string) {
  const api = useApi()
  return useQuery({
    queryKey: keys.setup(id),
    queryFn: () => call(api.GET('/workflows/{id}/trading/setup', { params: { path: { id } } })),
  })
}

/** What a workflow made, in the mode it trades in now. */
export function useTrading(id: string) {
  const api = useApi()
  return useQuery({
    queryKey: keys.trading(id),
    queryFn: () => call(api.GET('/workflows/{id}/trading', { params: { path: { id } } })),
    refetchInterval: every,
  })
}

const recent = 20

export function useExecutions(id: string) {
  const api = useApi()
  return useQuery({
    queryKey: keys.executions(id),
    queryFn: () =>
      call(
        api.GET('/workflows/{id}/executions', {
          params: { path: { id }, query: { limit: recent } },
        }),
      ),
    refetchInterval: every,
  })
}

export function useOrders(id: string) {
  const api = useApi()
  return useQuery({
    queryKey: keys.orders(id),
    queryFn: () =>
      call(
        api.GET('/workflows/{id}/orders', { params: { path: { id }, query: { limit: recent } } }),
      ),
    refetchInterval: every,
  })
}

/** Turns the kill switch on: no live orders, resting ones cancelled. It lowers risk, so it needs no signature. */
export function useKillSwitchOn() {
  const api = useApi()
  const queryClient = useQueryClient()

  return useMutation({
    mutationFn: () => call(api.PUT('/me/kill-switch', { body: { on: true } })),
    onSuccess: (state: Schemas['KillSwitch']) => {
      queryClient.setQueryData<Schemas['User']>(keys.me, (me) =>
        me ? { ...me, liveStopped: state.on, liveStoppedAt: state.since } : me,
      )
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: keys.me }),
  })
}

/** Switches a workflow off, its resting live orders cancelled too if asked. It lowers risk. */
export function useSwitchOff() {
  const api = useApi()
  const queryClient = useQueryClient()

  return useMutation({
    mutationFn: ({ id, cancelOrders }: { id: string; cancelOrders: boolean }) =>
      call(
        api.POST('/workflows/{id}/deactivate', {
          params: { path: { id }, query: cancelOrders ? { cancelOrders } : {} },
        }),
      ),
    onSettled: (_data, _error, { id }) => {
      void queryClient.invalidateQueries({ queryKey: keys.stats })
      void queryClient.invalidateQueries({ queryKey: keys.workflow(id) })
    },
  })
}
