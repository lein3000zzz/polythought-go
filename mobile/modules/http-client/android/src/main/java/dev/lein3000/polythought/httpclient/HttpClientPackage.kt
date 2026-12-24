package dev.lein3000.polythought.httpclient

import android.app.Application
import android.content.Context
import com.facebook.react.modules.network.OkHttpClientFactory
import com.facebook.react.modules.network.OkHttpClientProvider
import expo.modules.core.interfaces.ApplicationLifecycleListener
import expo.modules.core.interfaces.Package

/** Puts AppHttpClient in place as the app starts, before React Native makes a client. */
class HttpClientPackage : Package {
  override fun createApplicationLifecycleListeners(context: Context): List<ApplicationLifecycleListener> =
    listOf(HttpClientListener())
}

private class HttpClientListener : ApplicationLifecycleListener {
  override fun onCreate(application: Application) {
    OkHttpClientProvider.setOkHttpClientFactory(
      // React Native's own builder, for its cookie jar, which its modules count on.
      OkHttpClientFactory { AppHttpClient.configure(OkHttpClientProvider.createClientBuilder()) },
    )
    AppHttpClient.deleteCache(application.cacheDir)
  }
}
