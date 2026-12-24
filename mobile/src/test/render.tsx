import type { PersistedClient, Persister } from '@tanstack/query-persist-client-core'
import { render, screen, userEvent } from '@testing-library/react-native'
import Constants from 'expo-constants'
import type { ReactElement, ReactNode } from 'react'
import { SafeAreaProvider } from 'react-native-safe-area-context'

import { AccountsProvider, useAccounts } from '@/accounts/AccountsProvider'
import { AccountManager } from '@/accounts/manager'
import { accountStore, type Account } from '@/accounts/store'
import { AccountDataProvider } from '@/api/AccountData'
import { AskProvider } from '@/components/Ask'
import { LockProvider } from '@/lock/LockProvider'

import { mockKeystore } from './mocks'
import { fakeServer } from './server'

export const testAccount: Account = {
  id: 'acc-1',
  server: 'https://polythought.example.com',
  host: 'polythought.example.com',
  insecure: false,
  email: 'ada@example.com',
  userId: 'user-1',
  deviceId: 'dev-1',
  deviceName: 'Pixel 9',
  keyAlias: 'polythought-account-acc-1',
  addedAt: '2026-12-12T10:00:00Z',
}

export function newManager(fetch = fakeServer().fetch) {
  return new AccountManager({
    store: accountStore,
    deleteKey: async (alias) => {
      mockKeystore.delete(alias)
    },
    dropCache: async () => undefined,
    fetch,
  })
}

/** A persister in memory, as the file one keeps the cache between launches. */
export function memoryPersister(start?: PersistedClient) {
  let kept = start
  const persister: Persister = {
    persistClient: (c) => {
      kept = c
    },
    restoreClient: () => kept,
    removeClient: () => {
      kept = undefined
    },
  }
  return persister
}

const metrics = {
  frame: { x: 0, y: 0, width: 400, height: 800 },
  insets: { top: 0, left: 0, right: 0, bottom: 0 },
}

// The account in use, signed in, as the root layout gives it to the screens.
function Signed({
  persisterFor,
  children,
}: {
  persisterFor: (id: string) => Persister
  children: ReactNode
}) {
  const { active } = useAccounts()
  const account = active && !active.signedOut ? active : undefined

  return (
    <AskProvider accountId={active?.id}>
      <AccountDataProvider account={account} persisterFor={persisterFor} liveEvents={false}>
        {children}
      </AccountDataProvider>
    </AskProvider>
  )
}

/** Renders a screen among what the root layout puts around it, the lock open. */
export async function renderWith(
  manager: AccountManager,
  ui: ReactElement,
  persisterFor: (id: string) => Persister,
) {
  const result = await render(
    <SafeAreaProvider initialMetrics={metrics}>
      <AccountsProvider manager={manager}>
        <LockProvider enabled={false}>
          <Signed persisterFor={persisterFor}>{ui}</Signed>
        </LockProvider>
      </AccountsProvider>
    </SafeAreaProvider>,
  )
  return { ...result, manager }
}

export const freshTokens = (n = 1) => ({
  accessToken: `pd_${n}`,
  refreshToken: `pdr_${n}`,
  expiresAt: Date.now() + 3_600_000,
})

/** Renders a screen as the signed-in account sees it, talking to a fake server. */
export async function renderSignedIn(
  ui: ReactElement,
  server: ReturnType<typeof fakeServer>,
  { account = testAccount, persister = memoryPersister() } = {},
) {
  const manager = newManager(server.fetch)
  mockKeystore.add(account.keyAlias)
  await manager.add(account, freshTokens())

  return renderWith(manager, ui, () => persister)
}

/** Renders a screen with no account signed in, as when adding the first. */
export async function renderSignedOut(ui: ReactElement, manager = newManager()) {
  await manager.load()
  return renderWith(manager, ui, () => memoryPersister())
}

/** A cache as the phone kept it, its data fetched at `at`. */
export function keptCache(at: number, data: [readonly unknown[], unknown][]): PersistedClient {
  return {
    timestamp: at,
    buster: Constants.expoConfig?.version ?? 'dev',
    clientState: {
      mutations: [],
      queries: data.map(([queryKey, value]) => ({
        queryKey: [...queryKey],
        queryHash: JSON.stringify(queryKey),
        dehydratedAt: at,
        state: {
          data: value,
          dataUpdatedAt: at,
          dataUpdateCount: 1,
          error: null,
          errorUpdateCount: 0,
          errorUpdatedAt: 0,
          fetchFailureCount: 0,
          fetchFailureReason: null,
          fetchMeta: null,
          isInvalidated: false,
          status: 'success',
          fetchStatus: 'idle',
        },
      })),
    },
  }
}

/** Presses a button, by the name a screen reader says. */
export async function press(name: string | RegExp, role = 'button') {
  await userEvent.setup().press(await screen.findByRole(role as 'button', { name }))
}
