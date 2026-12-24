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

    // The account signed out on this phone that this sign-in takes the place of.
    if (replaces) await manager.signOut(replaces, { force: true })
    await manager.add(account, tokens)

    return account
  }
}
