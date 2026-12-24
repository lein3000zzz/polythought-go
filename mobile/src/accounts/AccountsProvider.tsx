import {
  createContext,
  use,
  useEffect,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from 'react'

import { DeviceKey } from '@modules/device-key'

import { dropCache } from '@/offline/persist'

import { AccountManager, type AccountsState } from './manager'
import { accountStore } from './store'

const ManagerContext = createContext<AccountManager | null>(null)

export function defaultManager(): AccountManager {
  return new AccountManager({
    store: accountStore,
    deleteKey: (alias) => DeviceKey.deleteKey(alias),
    dropCache,
  })
}

/** The phone's accounts, loaded from SecureStore as the app starts. */
export function AccountsProvider({
  children,
  manager: given,
}: {
  children: ReactNode
  manager?: AccountManager
}) {
  const [manager] = useState(() => given ?? defaultManager())

  useEffect(() => {
    if (!manager.getState().loaded) void manager.load()
  }, [manager])

  return <ManagerContext value={manager}>{children}</ManagerContext>
}

export function useAccountManager(): AccountManager {
  const manager = use(ManagerContext)
  if (!manager) throw new Error('useAccountManager is used outside AccountsProvider')
  return manager
}

export function useAccounts(): AccountsState {
  const manager = useAccountManager()
  return useSyncExternalStore(manager.subscribe, manager.getState)
}
