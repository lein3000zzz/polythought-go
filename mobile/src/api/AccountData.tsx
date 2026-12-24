import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  persistQueryClientRestore,
  persistQueryClientSubscribe,
  type Persister,
} from '@tanstack/query-persist-client-core'
import Constants from 'expo-constants'
import { createContext, use, useEffect, useMemo, type ComponentType, type ReactNode } from 'react'

import { useAccountManager } from '@/accounts/AccountsProvider'
import type { Account } from '@/accounts/store'
import { useLiveEvents } from '@/live/useLiveEvents'
import { filePersister, keepFor } from '@/offline/persist'

import { createApi, type Api } from './client'
import { ApiError, SignedOutError } from './errors'
import type { Session } from './session'

type AccountData = { account: Account; session: Session; api: Api }

const DataContext = createContext<AccountData | null>(null)

export function createQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        // Kept as long as it is shown offline.
        gcTime: keepFor,
        staleTime: 15_000,
        // Client errors will not change on a retry; network trouble and 5xx might.
        retry: (failures, error) =>
          failures < 2 &&
          !(error instanceof SignedOutError) &&
          !(error instanceof ApiError && error.status < 500),
      },
      // An action goes now or fails: offline it is never queued to go later.
      mutations: { networkMode: 'always', retry: false },
    },
  })
}

// Data kept by another version of the app is dropped, as its shape may have changed.
const buster = Constants.expoConfig?.version ?? 'dev'

// What the screens get with no account signed in: none of them asks for data then.
const idle = new QueryClient()

/**
 * The signed-in account's data: its API, and a query cache of its own, kept on the phone
 * to show offline and fed by the server's events while the app is in front. Each account
 * has a cache of its own, made anew as the app switches to it, so no data crosses from
 * one account to another.
 */
export function AccountDataProvider({
  account,
  children,
  persisterFor = filePersister,
  liveEvents = true,
}: {
  /** The account in use, signed in; none, and screens get no data. */
  account: Account | undefined
  children: ReactNode
  persisterFor?: (accountId: string) => Persister
  /** Reads the server's events; screens' tests go without. */
  liveEvents?: boolean
}) {
  const manager = useAccountManager()
  const id = account?.id

  const data = useMemo<AccountData | null>(() => {
    if (!account) return null
    const session = manager.session(account)
    return { account, session, api: createApi(session) }
  }, [manager, account])

  // A cache for each account, made as the app switches to it.
  const queryClient = useMemo(() => (id ? createQueryClient() : idle), [id])

  useEffect(() => {
    if (!id) return

    const persister = persisterFor(id)
    let unsubscribe: (() => void) | undefined
    let live = true

    void persistQueryClientRestore({ queryClient, persister, maxAge: keepFor, buster })
      .catch(() => undefined)
      .finally(() => {
        if (live) unsubscribe = persistQueryClientSubscribe({ queryClient, persister, buster })
      })

    return () => {
      live = false
      unsubscribe?.()
    }
  }, [id, queryClient, persisterFor])

  // The data of an account no longer in use leaves the memory, with its timers.
  useEffect(() => () => queryClient.clear(), [queryClient])

  return (
    <DataContext value={data}>
      <QueryClientProvider client={queryClient}>
        {data && liveEvents && <LiveEvents session={data.session} />}
        {children}
      </QueryClientProvider>
    </DataContext>
  )
}

function LiveEvents({ session }: { session: Session }) {
  useLiveEvents(session)
  return null
}

export function useAccountData(): AccountData {
  const data = use(DataContext)
  if (!data) throw new Error('useAccountData is used with no account signed in')
  return data
}

/**
 * A screen of the signed-in account's, made anew for each account: React Query's hooks
 * hold on to the cache they first had, so a screen that stayed as the app switched would
 * go on showing the other account. With no account signed in, it shows nothing.
 */
export function perAccount<P extends object>(Screen: ComponentType<P>) {
  return function PerAccount(props: P) {
    const data = use(DataContext)
    return data ? <Screen key={data.account.id} {...props} /> : null
  }
}

export function useApi(): Api {
  return useAccountData().api
}
