import { useCallback, useEffect, useRef, useState } from 'react'
import { BackHandler, Keyboard, Linking, StyleSheet, View } from 'react-native'
import { SafeAreaView } from 'react-native-safe-area-context'

import { Button } from '@/components/Button'
import { Text } from '@/components/Text'
import { useColors } from '@/theme/colors'

import type { Unlock } from './LockProvider'

/** What shows while the app is locked, over everything else. */
export function LockScreen({
  unlock,
  goOn,
}: {
  unlock(): Promise<Unlock>
  /** Opens the app with no check, if the phone still has no screen lock to check with. */
  goOn(): Promise<void>
}) {
  const colors = useColors()
  const [state, setState] = useState<'idle' | 'asking' | 'no-screen-lock'>('idle')
  const asked = useRef(false)

  const ask = useCallback(async () => {
    setState('asking')
    const result = await unlock()
    setState(result === 'no-screen-lock' ? 'no-screen-lock' : 'idle')
  }, [unlock])

  // Asks once as it shows; after a cancel, the button asks again.
  useEffect(() => {
    if (asked.current) return
    asked.current = true
    void ask()
  }, [ask])

  // The keyboard and the back button are the lock's, not the hidden page's beneath.
  useEffect(() => {
    Keyboard.dismiss()
    const sub = BackHandler.addEventListener('hardwareBackPress', () => {
      BackHandler.exitApp()
      return true
    })
    return () => sub.remove()
  }, [])

  return (
    <SafeAreaView style={[styles.fill, { backgroundColor: colors.background }]}>
      <View style={styles.content}>
        <Text variant="title" style={styles.center}>
          Polythought is locked
        </Text>

        {state === 'no-screen-lock' ? (
          <>
            <Text style={styles.center}>
              This phone has no screen lock, so the app cannot lock itself: anyone who can open the
              phone can open the app. Set a fingerprint, face, PIN or pattern in Android Settings,
              Security.
            </Text>
            <Button
              label="Open Android settings"
              onPress={() => void Linking.sendIntent('android.settings.SECURITY_SETTINGS')}
            />
            <Button
              label="Go on without a lock"
              variant="secondary"
              onPress={() => void goOn().then(() => setState('idle'))}
            />
          </>
        ) : (
          <>
            <Text color="mutedForeground" style={styles.center}>
              Unlock it with your fingerprint, face or screen lock.
            </Text>
            <Button label="Unlock" busy={state === 'asking'} onPress={() => void ask()} />
          </>
        )}
      </View>
    </SafeAreaView>
  )
}

const styles = StyleSheet.create({
  fill: { flex: 1 },
  content: { flex: 1, justifyContent: 'center', padding: 24, gap: 16 },
  center: { textAlign: 'center' },
})
