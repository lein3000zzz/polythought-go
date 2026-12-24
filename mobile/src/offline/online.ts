import NetInfo from '@react-native-community/netinfo'
import { focusManager, onlineManager } from '@tanstack/react-query'
import { useSyncExternalStore } from 'react'
import { AppState } from 'react-native'

let watching = false

/**
 * Tells React Query whether the phone is online, from Android's own view, and whether
 * the app is in front. Offline, queries wait and show what they had, and nothing is
 * sent; back in front, what is stale is fetched again.
 */
export function watchConnection(): void {
  if (watching) return
  watching = true

  onlineManager.setEventListener((setOnline) =>
    NetInfo.addEventListener((state) => {
      setOnline(state.isConnected !== false)
    }),
  )

  focusManager.setEventListener((setFocused) => {
    const sub = AppState.addEventListener('change', (state) => setFocused(state === 'active'))
    return () => sub.remove()
  })
}

/** Whether the phone is online now. */
export function useOnline(): boolean {
  return useSyncExternalStore(
    (onChange) => onlineManager.subscribe(onChange),
    () => onlineManager.isOnline(),
  )
}
