package dev.lein3000.polythought.httpclient

import java.io.File
import java.io.IOException
import java.net.InetAddress
import java.nio.file.Files
import okhttp3.Cache
import okhttp3.ConnectionPool
import okhttp3.Dns
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.SocketPolicy
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

class AppHttpClientTest {
  private val server = MockWebServer()
  private val cacheDir: File = Files.createTempDirectory("app").toFile()

  // As Expo's fetch takes the client: a builder made from it, for each request.
  private val client = AppHttpClient.configure(
    OkHttpClient.Builder().cache(Cache(File(cacheDir, "http-cache"), 1024 * 1024)),
  ).newBuilder().build()

  // What React Native uses with no factory set, but for its cache.
  private val stock = OkHttpClient()

  @Before
  fun start() = server.start(InetAddress.getByName("127.0.0.1"), 0)

  @After
  fun stop() {
    server.shutdown()
    cacheDir.deleteRecursively()
  }

  private fun get(path: String = "/api/v1/version") = Request.Builder().url(server.url(path)).build()

  private fun refresh() = Request.Builder().url(server.url("/api/v1/devices/refresh"))
    .post("{\"refreshToken\":\"pdr_1\"}".toRequestBody("application/json".toMediaType())).build()

  private fun send(client: OkHttpClient, request: Request): Int =
    client.newCall(request).execute().use {
      it.body?.string()
      it.code
    }

  /** How often the server gets the refresh, when it takes the first and drops the connection. */
  private fun refreshesWhenDropped(client: OkHttpClient): Int {
    server.enqueue(MockResponse().setBody("{}"))
    server.enqueue(MockResponse().setSocketPolicy(SocketPolicy.DISCONNECT_AFTER_REQUEST))
    server.enqueue(MockResponse().setBody("{}"))

    // The connection the version came on is used again, as before each refresh.
    assertEquals(200, send(client, get()))
    runCatching { send(client, refresh()) }

    return server.requestCount - 1
  }

  @Test
  fun aRefreshTheServerTookIsNotSentAgainWhenTheConnectionDrops() {
    assertEquals(1, refreshesWhenDropped(client))
    server.takeRequest()
    assertEquals("{\"refreshToken\":\"pdr_1\"}", server.takeRequest().body.readUtf8())
  }

  @Test
  fun okHttpLeftToItselfSendsItTwice() {
    assertEquals(2, refreshesWhenDropped(stock))
  }

  private fun refreshesWhenBusy(client: OkHttpClient): Int {
    server.enqueue(MockResponse().setResponseCode(503).setHeader("Retry-After", "0"))
    server.enqueue(MockResponse().setBody("{}"))
    send(client, refresh())
    return server.requestCount
  }

  @Test
  fun aRefreshIsNotSentAgainWhenTheServerIsBusy() {
    assertEquals(1, refreshesWhenBusy(client))
  }

  @Test
  fun okHttpLeftToItselfSendsItAgainWhenTheServerIsBusy() {
    assertEquals(2, refreshesWhenBusy(stock))
  }

  @Test
  fun aBodyIsNeverSentOnToWhereARedirectPoints() {
    val elsewhere = MockWebServer()
    elsewhere.start()
    try {
      for (code in listOf(301, 302, 303, 307, 308)) {
        server.enqueue(MockResponse().setResponseCode(code).setHeader("Location", elsewhere.url("/")))
        assertEquals(code, send(client, refresh()))
        server.enqueue(MockResponse().setResponseCode(code).setHeader("Location", elsewhere.url("/")))
        assertEquals(code, send(client, get()))
      }
      assertEquals(0, elsewhere.requestCount)
    } finally {
      elsewhere.shutdown()
    }
  }

  @Test
  fun aServerIsReachedAtItsOtherAddressWithTheBodySentOnce() {
    // The first address refuses, as a home server's IPv6 one may.
    val addresses = listOf("127.0.0.2", "127.0.0.1").map(InetAddress::getByName)
    val dual = client.newBuilder().dns(
      object : Dns {
        override fun lookup(hostname: String): List<InetAddress> = addresses
      },
    ).build()
    server.enqueue(MockResponse().setBody("{}"))

    assertEquals(200, send(dual, refresh()))
    assertEquals(1, server.requestCount)

    // Why retryOnConnectionFailure is not simply off.
    val off = dual.newBuilder().retryOnConnectionFailure(false).connectionPool(ConnectionPool()).build()
    repeat(3) { assertThrows(IOException::class.java) { send(off, get()) } }
    assertEquals(1, server.requestCount)
  }

  @Test
  fun answersAreNotKept() {
    assertNull(client.cache)
    repeat(2) { server.enqueue(MockResponse().setBody("{}").setHeader("Cache-Control", "max-age=60")) }
    repeat(2) { send(client, get("/api/v1/me")) }
    assertEquals(2, server.requestCount)
  }

  @Test
  fun answersKeptBeforeAreDeletedAndNothingElse() {
    val kept = File(cacheDir, "http-cache").apply { mkdirs() }
    File(kept, "journal").writeText("me")
    val other = File(cacheDir, "other").apply { writeText("stays") }

    AppHttpClient.deleteCache(cacheDir)

    assertFalse(kept.exists())
    assertTrue(other.exists())
    // With nothing there, it is no error.
    AppHttpClient.deleteCache(cacheDir)
  }
}
