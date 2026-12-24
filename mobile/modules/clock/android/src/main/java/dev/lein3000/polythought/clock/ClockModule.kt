package dev.lein3000.polythought.clock

import android.os.SystemClock
import expo.modules.kotlin.modules.Module
import expo.modules.kotlin.modules.ModuleDefinition

/** The time since the phone started, its sleep included, which nobody can set. */
class ClockModule : Module() {
  override fun definition() = ModuleDefinition {
    Name("PolythoughtClock")

    Function("elapsed") { SystemClock.elapsedRealtime().toDouble() }
  }
}
