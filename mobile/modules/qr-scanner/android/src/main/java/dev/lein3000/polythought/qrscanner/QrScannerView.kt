package dev.lein3000.polythought.qrscanner

import android.content.Context
import android.util.Log
import android.util.Size
import android.view.ViewGroup.LayoutParams.MATCH_PARENT
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.ImageProxy
import androidx.camera.core.Preview
import androidx.camera.core.resolutionselector.ResolutionSelector
import androidx.camera.core.resolutionselector.ResolutionStrategy
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.core.content.ContextCompat
import androidx.lifecycle.LifecycleOwner
import expo.modules.kotlin.AppContext
import expo.modules.kotlin.viewevent.EventDispatcher
import expo.modules.kotlin.views.ExpoView
import java.util.concurrent.Executors

/**
 * The back camera's picture, read for QR codes on the phone itself (QrDecoder). The camera
 * is on only while the view is on screen and the app in front.
 */
class QrScannerView(context: Context, appContext: AppContext) : ExpoView(context, appContext) {
  private val onScanned by EventDispatcher<Map<String, Any>>()

  // The camera's picture is laid out by Android, as React Native does not know of it.
  override val shouldUseAndroidLayout = true

  private val picture = PreviewView(context).apply {
    // Drawn in the app's own window, so what covers the page covers it too.
    implementationMode = PreviewView.ImplementationMode.COMPATIBLE
  }
  private val decoder = QrDecoder()
  private val worker = Executors.newSingleThreadExecutor()

  private var provider: ProcessCameraProvider? = null
  private var preview: Preview? = null
  private var analysis: ImageAnalysis? = null

  init {
    addView(picture, LayoutParams(MATCH_PARENT, MATCH_PARENT))
  }

  override fun onAttachedToWindow() {
    super.onAttachedToWindow()

    val future = ProcessCameraProvider.getInstance(context)
    future.addListener({
      try {
        // It may have left the screen while the camera was got ready.
        if (isAttachedToWindow) start(future.get())
      } catch (e: Exception) {
        // No camera, or another app has it: the page offers to type the address.
        Log.w(TAG, "The camera could not start", e)
      }
    }, ContextCompat.getMainExecutor(context))
  }

  override fun onDetachedFromWindow() {
    stop()
    super.onDetachedFromWindow()
  }

  private fun start(cameras: ProcessCameraProvider) {
    val owner = appContext.currentActivity as? LifecycleOwner ?: return
    stop()

    val shown = Preview.Builder().build().also { it.surfaceProvider = picture.surfaceProvider }
    val read = ImageAnalysis.Builder()
      // Enough to read a code across a desk, and quick on a slow phone.
      .setResolutionSelector(
        ResolutionSelector.Builder().setResolutionStrategy(
          ResolutionStrategy(Size(1280, 720), ResolutionStrategy.FALLBACK_RULE_CLOSEST_HIGHER_THEN_LOWER),
        ).build(),
      )
      .setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST)
      .build()
      .also { it.setAnalyzer(worker, ::read) }

    cameras.bindToLifecycle(owner, CameraSelector.DEFAULT_BACK_CAMERA, shown, read)
    provider = cameras
    preview = shown
    analysis = read
  }

  /** Turns off what this view turned on, and nothing else. */
  private fun stop() {
    analysis?.clearAnalyzer()
    val on = listOfNotNull(preview, analysis)
    if (on.isNotEmpty()) provider?.unbind(*on.toTypedArray())
    preview = null
    analysis = null
    provider = null
  }

  fun release() {
    stop()
    worker.shutdown()
  }

  private fun read(image: ImageProxy) {
    val text = image.use {
      // The first plane of a YUV picture is its brightness.
      val plane = it.planes[0]
      val bytes = ByteArray(plane.buffer.remaining()).also(plane.buffer::get)
      decoder.decode(bytes, plane.rowStride, it.width, it.height)
    } ?: return

    post { if (isAttachedToWindow) onScanned(mapOf("data" to text)) }
  }

  companion object {
    private const val TAG = "PolythoughtQrScanner"
  }
}
