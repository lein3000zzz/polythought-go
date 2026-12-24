import { requireNativeModule } from 'expo'

const Clock = requireNativeModule<{ elapsed(): number }>('PolythoughtClock')

/**
 * Milliseconds since the phone started, its sleep included. Unlike Date.now(), nobody can
 * set it; unlike performance.now(), it does not stop while the phone sleeps.
 */
export function elapsed(): number {
  return Clock.elapsed()
}
