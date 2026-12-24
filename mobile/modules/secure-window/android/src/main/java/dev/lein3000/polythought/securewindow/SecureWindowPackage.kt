package dev.lein3000.polythought.securewindow

import android.app.Activity
import android.content.Context
import android.os.Bundle
import android.view.WindowManager
import expo.modules.core.interfaces.Package
import expo.modules.core.interfaces.ReactActivityLifecycleListener

/**
 * Marks the app's window secure as it is made, before it draws anything: Android shows
 * no picture of it in the app switcher, and takes no screenshot or recording of it.
 */
class SecureWindowPackage : Package {
  override fun createReactActivityLifecycleListeners(activityContext: Context): List<ReactActivityLifecycleListener> =
    listOf(SecureWindowListener())
}

private class SecureWindowListener : ReactActivityLifecycleListener {
  override fun onCreate(activity: Activity, savedInstanceState: Bundle?) {
    activity.window.setFlags(WindowManager.LayoutParams.FLAG_SECURE, WindowManager.LayoutParams.FLAG_SECURE)
  }
}
