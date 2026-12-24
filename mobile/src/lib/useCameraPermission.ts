import { useCallback, useEffect, useState } from 'react'
import { PermissionsAndroid } from 'react-native'

import { useAppActive } from './appState'

const camera = 'android.permission.CAMERA'

/** `blocked` once Android no longer asks: it is turned on in its settings only. */
export type CameraPermission = 'unknown' | 'granted' | 'ask' | 'blocked'

/** Whether the app may use the camera, read again as the app comes back from the settings. */
export function useCameraPermission() {
  const [permission, setPermission] = useState<CameraPermission>('unknown')
  const active = useAppActive()

  useEffect(() => {
    if (!active) return

    let live = true
    void PermissionsAndroid.check(camera).then((granted) => {
      if (!live) return
      setPermission((p) => (granted ? 'granted' : p === 'blocked' ? p : 'ask'))
    })
    return () => {
      live = false
    }
  }, [active])

  const request = useCallback(async () => {
    const result = await PermissionsAndroid.request(camera)
    setPermission(
      result === 'granted' ? 'granted' : result === 'never_ask_again' ? 'blocked' : 'ask',
    )
  }, [])

  return { permission, request }
}
