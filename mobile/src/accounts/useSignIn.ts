import { uuid } from 'expo'
import * as Device from 'expo-device'

import { DeviceKey } from '@modules/device-key'

import { useAccountManager } from './AccountsProvider'
import type { Server } from './server'
import { signIn, type Credentials } from './signIn'

/** Signs the phone in to a server and adds the account, replacing one if asked. */
export function useSignIn() {
  const manager = useAccountManager()

  return async (server: Server, credentials: Credentials, replaces?: string) => {
    const { account, tokens } = await signIn(server, credentials, {
      createKey: (alias) => DeviceKey.createKey(alias),
      deleteKey: (alias) => DeviceKey.deleteKey(alias),
      deviceName: Device.modelName ?? 'Android phone',
      newId: () => uuid.v4(),
    })

    await manager.add(account, tokens)

    // The account this sign-in takes the place of. The ID may come from a link: only one
    // signed out already, on the same server, goes.
    const old = manager.getState().accounts.find((a) => a.id === replaces)
    if (old?.signedOut && old.server === server.origin) {
      await manager.signOut(old.id, { force: true })
    }

    return account
  }
}
