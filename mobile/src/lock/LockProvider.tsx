import * as LocalAuthentication from 'expo-local-authentication'
import {
  createContext,
  use,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import { AppState, StyleSheet, View } from 'react-native'

import { accountStore } from '@/accounts/store'
import { elapsed } from '@modules/clock'
import { useColors } from '@/theme/colors'

import { LockScreen } from './LockScreen'
import { defaultLockAfter, isLockAfter, shouldLock, type LockAfter } from './timing'

type Lock = {
  locked: boolean
  lockAfter: LockAfter
  setLockAfter(minutes: LockAfter): void
  /**
   * Runs work that shows Android's own screens over the app, such as a permission
   * dialog: leaving for them, for up to a minute, does not lock the app.
   */
  whilePaused<T>(work: () => Promise<T>): Promise<T>
}

const LockContext = createContext<Lock | null>(null)

export type Unlock = 'unlocked' | 'cancelled' | 'no-screen-lock'

/** Asks for a biometric or the screen lock, Android's own prompt. */
export async function authenticate(): Promise<Unlock> {
  const level = await LocalAuthentication.getEnrolledLevelAsync()
  if (level === LocalAuthentication.SecurityLevel.NONE) return 'no-screen-lock'

  const result = await LocalAuthentication.authenticateAsync({
    promptMessage: 'Unlock Polythought',
    cancelLabel: 'Cancel',
  })
  if (result.success) return 'unlocked'

  return result.error === 'not_enrolled' || result.error === 'passcode_not_set'
    ? 'no-screen-lock'
    : 'cancelled'
}

/** The minutes Android's own screens may take, even when the app locks at once. */
const pausedFor = 1

/**
 * The app lock: it locks as the app starts, and after the chosen time in the background,
 * and the device's biometrics or screen lock open it. While locked, the app beneath is
 * kept as it was, hidden, and out of reach of a screen reader. In the background a blank
 * cover hides it too, so coming back never shows a glimpse of it before it locks. With no
 * account there is nothing to hide, so it does not lock.
 */
export function LockProvider({
  children,
  enabled,
  now = elapsed,
}: {
  children: ReactNode
  /** Whether there is anything to protect: an account on the phone. */
  enabled: boolean
  /** The phone's running time in milliseconds, not the clock on its screen. */
  now?: () => number
}) {
  const colors = useColors()
  // With no account yet it starts open, and stays so as the first is added: the user is here.
  const [locked, setLocked] = useState(enabled)
  const [covered, setCovered] = useState(false)
  const [lockAfter, setLockAfterState] = useState<LockAfter>(defaultLockAfter)
  const lockAfterRef = useRef(lockAfter)
  const enabledRef = useRef(enabled)
  const left = useRef<{ at: number; paused: boolean } | null>(null)
  const paused = useRef(0)

  useEffect(() => {
    enabledRef.current = enabled
  }, [enabled])

  useEffect(() => {
    accountStore.lockAfter().then(
      (m) => {
        if (isLockAfter(m)) {
          lockAfterRef.current = m
          setLockAfterState(m)
        }
      },
      // Not read: the default stands.
      () => undefined,
    )
  }, [])

  useEffect(() => {
    const sub = AppState.addEventListener('change', (state) => {
      if (state === 'active') {
        const was = left.current
        left.current = null
        const after = was?.paused ? Math.max(pausedFor, lockAfterRef.current) : lockAfterRef.current
        if (enabledRef.current && shouldLock(was?.at ?? null, now(), after)) setLocked(true)
        setCovered(false)
      } else if (state === 'background' && left.current === null) {
        left.current = { at: now(), paused: paused.current > 0 }
        setCovered(paused.current === 0)
      }
    })
    return () => sub.remove()
  }, [now])

  const setLockAfter = useCallback((minutes: LockAfter) => {
    lockAfterRef.current = minutes
    setLockAfterState(minutes)
    accountStore.setLockAfter(minutes).catch(() => undefined)
  }, [])

  const whilePaused = useCallback(async <T,>(work: () => Promise<T>): Promise<T> => {
    paused.current++
    try {
      return await work()
    } finally {
      paused.current--
    }
  }, [])

  const unlock = useCallback(async (): Promise<Unlock> => {
    // A prompt that fails to show leaves the app locked, to try again.
    const result = await whilePaused(authenticate).catch((): Unlock => 'cancelled')
    if (result === 'unlocked') {
      // The screen lock's own page took the app's place: that was not leaving it.
      left.current = null
      setLocked(false)
    }
    return result
  }, [whilePaused])

  // Asked again as it is pressed: a screen lock may have been set since.
  const goOn = useCallback(async () => {
    const level = await LocalAuthentication.getEnrolledLevelAsync().catch(() => undefined)
    if (level === LocalAuthentication.SecurityLevel.NONE) setLocked(false)
    else await unlock()
  }, [unlock])

  const showLock = enabled && locked
  const hidden = showLock || (enabled && covered)

  const value = useMemo(
    () => ({ locked: showLock, lockAfter, setLockAfter, whilePaused }),
    [showLock, lockAfter, setLockAfter, whilePaused],
  )

  return (
    <LockContext value={value}>
      <View
        style={styles.fill}
        importantForAccessibility={hidden ? 'no-hide-descendants' : 'auto'}
        accessibilityElementsHidden={hidden}
      >
        {children}
      </View>
      {showLock ? (
        <View style={StyleSheet.absoluteFill}>
          <LockScreen unlock={unlock} goOn={goOn} />
        </View>
      ) : hidden ? (
        <View
          testID="cover"
          style={[StyleSheet.absoluteFill, { backgroundColor: colors.background }]}
        />
      ) : null}
    </LockContext>
  )
}

export function useLock(): Lock {
  const lock = use(LockContext)
  if (!lock) throw new Error('useLock is used outside LockProvider')
  return lock
}

const styles = StyleSheet.create({ fill: { flex: 1 } })
