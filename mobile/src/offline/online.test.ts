import NetInfo, { type NetInfoState } from '@react-native-community/netinfo'
import { focusManager, onlineManager } from '@tanstack/react-query'
import { AppState, type AppStateStatus } from 'react-native'

import { watchConnection } from './online'

describe('watchConnection', () => {
  it('follows Android’s word on the connection, and whether the app is in front', () => {
    let network!: (s: Partial<NetInfoState>) => void
    let app!: (s: AppStateStatus) => void
    const listen = jest.spyOn(NetInfo, 'addEventListener').mockImplementation((l) => {
      network = l as typeof network
      return () => undefined
    })
    jest.spyOn(AppState, 'addEventListener').mockImplementation((_, l) => {
      app = l as typeof app
      return { remove: () => undefined } as ReturnType<typeof AppState.addEventListener>
    })
    const stop = [onlineManager.subscribe(() => undefined), focusManager.subscribe(() => undefined)]

    watchConnection()
    watchConnection()
    expect(listen).toHaveBeenCalledTimes(1)

    network({ isConnected: false })
    expect(onlineManager.isOnline()).toBe(false)
    // Not known yet is no reason to turn everything off.
    network({ isConnected: null })
    expect(onlineManager.isOnline()).toBe(true)

    app('background')
    expect(focusManager.isFocused()).toBe(false)
    app('active')
    expect(focusManager.isFocused()).toBe(true)

    for (const s of stop) s()
  })
})
