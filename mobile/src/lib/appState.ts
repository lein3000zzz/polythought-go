import { useSyncExternalStore } from 'react'
import { AppState } from 'react-native'

function subscribe(onChange: () => void) {
  const sub = AppState.addEventListener('change', onChange)
  return () => sub.remove()
}

/** Whether the app is in front, as Android says. */
export function useAppActive(): boolean {
  return useSyncExternalStore(subscribe, () => AppState.currentState === 'active')
}
