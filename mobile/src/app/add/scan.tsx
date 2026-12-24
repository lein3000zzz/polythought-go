import { CameraView, useCameraPermissions } from 'expo-camera'
import { useRouter } from 'expo-router'
import { useRef, useState } from 'react'
import { StyleSheet, View } from 'react-native'

import { parsePairingLink } from '@/accounts/server'
import { Banner } from '@/components/Banner'
import { Button } from '@/components/Button'
import { Screen } from '@/components/Screen'
import { Text } from '@/components/Text'
import { useLock } from '@/lock/LockProvider'

/** Scans the pairing QR code a browser shows at Settings, Devices. */
export default function ScanScreen() {
  const router = useRouter()
  const lock = useLock()
  const [permission, requestPermission] = useCameraPermissions()
  const [error, setError] = useState<string>()
  const done = useRef(false)
  const last = useRef('')

  if (!permission) return <Screen>{null}</Screen>

  if (!permission.granted) {
    return (
      <Screen>
        <Text>
          The app reads the QR code with the camera, and does nothing else with it: no picture is
          kept.
        </Text>
        {permission.canAskAgain ? (
          <Button
            label="Allow the camera"
            onPress={() => void lock.whilePaused(requestPermission)}
          />
        ) : (
          <Text color="mutedForeground">
            The camera is turned off for this app. Turn it on in Android Settings, Apps,
            Polythought, Permissions, or type the address instead.
          </Text>
        )}
        <Button
          label="Type the address"
          variant="secondary"
          onPress={() => router.replace('/add')}
        />
      </Screen>
    )
  }

  const scanned = (data: string) => {
    if (done.current || data === last.current) return
    last.current = data

    const pairing = parsePairingLink(data)
    if (!pairing.ok) {
      setError(pairing.error)
      return
    }

    done.current = true
    router.replace({
      pathname: '/add/sign-in',
      params: { server: pairing.value.server.origin, code: pairing.value.code },
    })
  }

  return (
    <View style={styles.fill}>
      <CameraView
        style={styles.fill}
        facing="back"
        barcodeScannerSettings={{ barcodeTypes: ['qr'] }}
        onBarcodeScanned={({ data }) => scanned(data)}
        accessibilityLabel="Camera, looking for the QR code"
      />
      <View style={styles.bottom}>
        {error ? (
          <Banner tone="danger" text={error} />
        ) : (
          <Banner text="Point the camera at the QR code in Settings, Devices." />
        )}
        <Button
          label="Type the address"
          variant="secondary"
          onPress={() => router.replace('/add')}
        />
      </View>
    </View>
  )
}

const styles = StyleSheet.create({
  fill: { flex: 1 },
  bottom: { position: 'absolute', left: 16, right: 16, bottom: 32, gap: 12 },
})
