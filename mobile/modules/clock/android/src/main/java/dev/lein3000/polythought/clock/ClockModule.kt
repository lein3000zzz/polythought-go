package dev.lein3000.polythought.clock

import android.os.SystemClock
import android.provider.Settings
import expo.modules.kotlin.modules.Module
import expo.modules.kotlin.modules.ModuleDefinition

/**
 * The time since the phone started, its sleep included, which nobody can set, and which
 * start that is: two times are only comparable within one.
 */
class ClockModule : Module() {
  override fun definition() = ModuleDefinition {
    Name("PolythoughtClock")

    Function("elapsed") { SystemClock.elapsedRealtime().toDouble() }

    // How many times the phone has started, or null where Android does not say.
    Function("boot") {
      appContext.reactContext?.contentResolver
        ?.let { Settings.Global.getInt(it, Settings.Global.BOOT_COUNT, -1) }
        ?.takeIf { it >= 0 }
    }
  }
}
