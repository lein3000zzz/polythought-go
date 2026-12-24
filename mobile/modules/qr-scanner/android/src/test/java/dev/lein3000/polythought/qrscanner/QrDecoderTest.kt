package dev.lein3000.polythought.qrscanner

import com.google.zxing.BarcodeFormat
import com.google.zxing.qrcode.QRCodeWriter
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class QrDecoderTest {
  private val link = "polythought://pair?server=https%3A%2F%2Fpolythought.example.com&code=ABCDEFGHJKMN"
  private val decoder = QrDecoder()

  private val width = 640
  private val height = 480

  /** A picture with the code in it, off its middle, each row padded to `stride`. */
  private fun picture(stride: Int, dark: Byte = 20, light: Byte = -20, turned: Boolean = false): ByteArray {
    val code = QRCodeWriter().encode(link, BarcodeFormat.QR_CODE, 300, 300)
    // The last row has no padding, as Android gives it.
    val bytes = ByteArray(stride * (height - 1) + width) { light }
    for (y in 0 until 300) {
      for (x in 0 until 300) {
        val on = if (turned) code[y, 299 - x] else code[x, y]
        if (on) bytes[(y + 100) * stride + x + 200] = dark
      }
    }
    return bytes
  }

  @Test
  fun readsAPairingCode() {
    assertEquals(link, decoder.decode(picture(width), width, width, height))
  }

  @Test
  fun readsItWithPaddedRows() {
    assertEquals(link, decoder.decode(picture(704), 704, width, height))
  }

  @Test
  fun readsItSideways() {
    assertEquals(link, decoder.decode(picture(width, turned = true), width, width, height))
  }

  @Test
  fun readsItLightOnDark() {
    assertEquals(link, decoder.decode(picture(width, dark = -20, light = 20), width, width, height))
  }

  @Test
  fun findsNothingInAnEmptyOrCutPicture() {
    assertNull(decoder.decode(ByteArray(width * height), width, width, height))
    assertNull(decoder.decode(ByteArray(10), width, width, height))
    assertNull(decoder.decode(ByteArray(0), 0, 0, 0))
  }
}
