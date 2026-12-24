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

import { LockScreen } from './LockScreen'
import { defaultLockAfter, isLockAfter, shouldLock, type LockAfter } from './timing'

type Lock = {
  locked: boolean
  lockAfter: LockAfter
  setLockAfter(minutes: LockAfter): void
  /**
   * Runs work that shows Android's own screens over the app, such as a permission
   * dialog: leaving for them does not count as going to the background.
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

/**
 * The app lock: it locks as the app starts, and after the chosen time in the background,
 * and the device's biometrics or screen lock open it. While locked, the app beneath is
 * kept as it was, hidden, and out of reach of a screen reader. With no account there is
 * nothing to hide, so it does not lock.
 */
export function LockProvider({
  children,
  enabled,
  now = Date.now,
}: {
  children: ReactNode
  /** Whether there is anything to protect: an account on the phone. */
  enabled: boolean
  now?: () => number
}) {
  const [locked, setLocked] = useState(true)
  const [lockAfter, setLockAfterState] = useState<LockAfter>(defaultLockAfter)
  const leftAt = useRef<number | null>(null)
  const paused = useRef(0)
  const lockAfterRef = useRef(lockAfter)
  // Once there is an account to protect, it was just added: the user is here.
  const wasEnabled = useRef(enabled)

  useEffect(() => {
    void accountStore.lockAfter().then((m) => {
      if (isLockAfter(m)) {
        lockAfterRef.current = m
        setLockAfterState(m)
      }
    })
  }, [])

  useEffect(() => {
    if (enabled && !wasEnabled.current) setLocked(false)
    wasEnabled.current = enabled
  }, [enabled])

  useEffect(() => {
    const sub = AppState.addEventListener('change', (state) => {
      if (state === 'active') {
        if (shouldLock(leftAt.current, now(), lockAfterRef.current)) setLocked(true)
        leftAt.current = null
      } else if (state === 'background' && paused.current === 0 && leftAt.current === null) {
        leftAt.current = now()
      }
    })
    return () => sub.remove()
  }, [now])

  const setLockAfter = useCallback((minutes: LockAfter) => {
    lockAfterRef.current = minutes
    setLockAfterState(minutes)
    void accountStore.setLockAfter(minutes)
  }, [])

  const whilePaused = useCallback(async <T,>(work: () => Promise<T>): Promise<T> => {
    paused.current++
    try {
      return await work()
    } finally {
      // Android hands the app back a moment after its screen closes.
      setTimeout(() => {
        paused.current--
      }, 1000)
    }
  }, [])

  const unlock = useCallback(async (): Promise<Unlock> => {
    const result = await whilePaused(authenticate)
    if (result === 'unlocked') setLocked(false)
    return result
  }, [whilePaused])

  const value = useMemo(
    () => ({ locked: enabled && locked, lockAfter, setLockAfter, whilePaused }),
    [enabled, locked, lockAfter, setLockAfter, whilePaused],
  )

  const showLock = enabled && locked

  return (
    <LockContext value={value}>
      <View
        style={styles.fill}
        importantForAccessibility={showLock ? 'no-hide-descendants' : 'auto'}
        accessibilityElementsHidden={showLock}
      >
        {children}
      </View>
      {showLock && (
        <View style={StyleSheet.absoluteFill}>
          <LockScreen unlock={unlock} goOn={() => setLocked(false)} />
        </View>
      )}
    </LockContext>
  )
}

export function useLock(): Lock {
  const lock = use(LockContext)
  if (!lock) throw new Error('useLock is used outside LockProvider')
  return lock
}

const styles = StyleSheet.create({ fill: { flex: 1 } })
