import type { PersistedClient, Persister } from '@tanstack/query-persist-client-core'
import { render } from '@testing-library/react-native'
import type { ReactElement } from 'react'
import { Alert, type AlertButton } from 'react-native'
import { SafeAreaProvider } from 'react-native-safe-area-context'

import { AccountsProvider } from '@/accounts/AccountsProvider'
import { AccountManager } from '@/accounts/manager'
import { accountStore, type Account } from '@/accounts/store'
import { AccountDataProvider } from '@/api/AccountData'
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

const surround = (manager: AccountManager, account: Account | undefined, ui: ReactElement, persister: Persister) => (
  <SafeAreaProvider
    initialMetrics={{ frame: { x: 0, y: 0, width: 400, height: 800 }, insets: { top: 0, left: 0, right: 0, bottom: 0 } }}
  >
    <AccountsProvider manager={manager}>
      <LockProvider enabled={false}>
        <AccountDataProvider account={account} persisterFor={() => persister} liveEvents={false}>
          {ui}
        </AccountDataProvider>
      </LockProvider>
    </AccountsProvider>
  </SafeAreaProvider>
)

/** Renders a screen as the signed-in account sees it, talking to a fake server. */
export async function renderSignedIn(
  ui: ReactElement,
  server: ReturnType<typeof fakeServer>,
  { account = testAccount, persister = memoryPersister() } = {},
) {
  const manager = newManager(server.fetch)
  mockKeystore.add(account.keyAlias)
  await manager.add(account, {
    accessToken: 'pd_1',
    refreshToken: 'pdr_1',
    expiresAt: Date.now() + 3_600_000,
  })

  const result = await render(surround(manager, manager.getState().active, ui, persister))
  return { ...result, manager }
}

/** Renders a screen with no account signed in, as when adding the first. */
export async function renderSignedOut(ui: ReactElement, manager = newManager()) {
  await manager.load()
  const result = await render(surround(manager, undefined, ui, memoryPersister()))
  return { ...result, manager }
}

/** Answers the next alert by pressing the button with this text. */
export function answerAlert(text: string) {
  return jest.spyOn(Alert, 'alert').mockImplementationOnce((_title, _message, buttons) => {
    const button = (buttons as AlertButton[] | undefined)?.find((b) => b.text === text)
    if (!button) throw new Error(`no button "${text}" in the alert`)
    button.onPress?.()
  })
}
