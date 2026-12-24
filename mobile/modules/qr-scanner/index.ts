import { requireNativeView } from 'expo'
import type { ViewProps } from 'react-native'

type Props = ViewProps & {
  /** A QR code in view: its text. Called for each picture it is read in. */
  onScanned(e: { nativeEvent: { data: string } }): void
}

/**
 * The back camera, reading QR codes on the phone itself with ZXing: nothing is kept or
 * sent. It needs the camera permission first.
 */
export const QrScanner = requireNativeView<Props>('PolythoughtQrScanner')
