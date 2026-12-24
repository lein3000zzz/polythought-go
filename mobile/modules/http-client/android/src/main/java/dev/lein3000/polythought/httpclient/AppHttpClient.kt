package dev.lein3000.polythought.httpclient

import java.io.File
import java.util.concurrent.TimeUnit
import okhttp3.Interceptor
import okhttp3.MediaType
import okhttp3.OkHttpClient
import okhttp3.RequestBody
import okhttp3.Response
import okio.BufferedSink

/**
 * The client all the app's requests go through, React Native's fetch and Expo's alike.
 *
 * Left to itself, OkHttp sends a request again when its connection drops, or when a 503
 * says Retry-After: 0. The server may have taken it the first time. A refresh token may be
 * sent again only for a short while and by the rules in src/api/session.ts, which alone
 * decides it: sent again behind its back, it signs the phone out. OkHttp follows redirects too, sending a password or a token to
 * wherever the answer points, and keeps answers on disk, unencrypted.
 *
 * retryOnConnectionFailure stays on: a body that may be written once is never sent again
 * once it started to go, whatever that setting. Turned off, OkHttp would also stop trying a
 * server's other addresses, and one with an IPv6 address that leads nowhere would never be
 * reached (AppHttpClientTest).
 *
 * An address that says nothing is given up after CONNECT_SECONDS, for the next one: React
 * Native sets no limit, and the app's own would end the request before the next was tried.
 *
 * Over HTTP/2 all requests share a connection, and one gone silent looks well: a request
 * given up leaves it there for the next. A ping it does not answer closes it.
 *
 * Kept apart from Android so it can be tested on the JVM against a real server.
 */
object AppHttpClient {
  const val CONNECT_SECONDS = 5L
  const val PING_SECONDS = 15L

  fun configure(builder: OkHttpClient.Builder): OkHttpClient = builder
    .followRedirects(false)
    .followSslRedirects(false)
    .cache(null)
    .connectTimeout(CONNECT_SECONDS, TimeUnit.SECONDS)
    .pingInterval(PING_SECONDS, TimeUnit.SECONDS)
    .addInterceptor(SendOnce)
    .build()

  /** Deletes the answers an earlier version kept, where React Native keeps them. */
  fun deleteCache(cacheDir: File) {
    File(cacheDir, "http-cache").deleteRecursively()
  }
}

/** Sends a request with a body once, whatever happens to it. */
private object SendOnce : Interceptor {
  override fun intercept(chain: Interceptor.Chain): Response {
    val request = chain.request()
    val body = request.body ?: return chain.proceed(request)

    return chain.proceed(request.newBuilder().method(request.method, OneShot(body)).build())
  }
}

/** A body OkHttp may write only once, so it never sends the request again by itself. */
private class OneShot(private val body: RequestBody) : RequestBody() {
  override fun contentType(): MediaType? = body.contentType()

  override fun contentLength(): Long = body.contentLength()

  override fun isDuplex(): Boolean = body.isDuplex()

  override fun isOneShot(): Boolean = true

  override fun writeTo(sink: BufferedSink) = body.writeTo(sink)
}
