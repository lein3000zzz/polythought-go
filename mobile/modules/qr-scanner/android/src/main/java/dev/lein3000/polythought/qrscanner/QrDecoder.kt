package dev.lein3000.polythought.qrscanner

import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.LuminanceSource
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.ReaderException
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader

/** Reads a QR code from a camera picture's brightness. Kept apart from the camera so it can be tested on the JVM. */
class QrDecoder {
  private val reader = QRCodeReader()
  private val hints = mapOf(DecodeHintType.TRY_HARDER to true)

  /**
   * The text of the QR code in the picture, or null with none. `luminance` is a byte a
   * pixel, `rowStride` bytes from one row to the next, which may be more than the width.
   */
  fun decode(luminance: ByteArray, rowStride: Int, width: Int, height: Int): String? {
    // The last row may come without its padding.
    val needed = rowStride * (height - 1) + width
    if (width <= 0 || height <= 0 || rowStride < width || luminance.size < needed) return null

    val source = PlanarYUVLuminanceSource(luminance, rowStride, height, 0, 0, width, height, false)

    // A page in a dark theme may show the code light on dark.
    return read(source) ?: read(source.invert())
  }

  private fun read(source: LuminanceSource): String? = try {
    reader.decode(BinaryBitmap(HybridBinarizer(source)), hints).text
  } catch (e: ReaderException) {
    null
  } finally {
    reader.reset()
  }
}
