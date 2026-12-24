package dev.lein3000.polythought.qrscanner

import expo.modules.kotlin.modules.Module
import expo.modules.kotlin.modules.ModuleDefinition

class QrScannerModule : Module() {
  override fun definition() = ModuleDefinition {
    Name("PolythoughtQrScanner")

    View(QrScannerView::class) {
      Events("onScanned")

      OnViewDestroys<QrScannerView> { view -> view.release() }
    }
  }
}
