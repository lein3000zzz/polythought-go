import { requireNativeModule } from 'expo'

const Clock = requireNativeModule<{ elapsed(): number; boot(): number | null }>('PolythoughtClock')

/**
 * Milliseconds since the phone started, its sleep included. Unlike Date.now(), nobody can
 * set it; unlike performance.now(), it does not stop while the phone sleeps.
 */
export function elapsed(): number {
  return Clock.elapsed()
}

/**
 * Which start of the phone this is, or null where Android does not say: elapsed() begins
 * anew with each, so times from two of them say nothing of each other.
 */
export function boot(): number | null {
  return Clock.boot()
}
