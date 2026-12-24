package dev.lein3000.polythought.httpclient

import java.io.File
import java.io.IOException
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.ServerSocket
import java.net.Socket
import java.net.SocketTimeoutException
import java.nio.file.Files
import java.util.Collections
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.concurrent.thread
import okhttp3.Cache
import okhttp3.ConnectionPool
import okhttp3.Dns
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Protocol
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

  /** Sends it, giving up after `seconds`, as the app's own limit does. */
  private fun send(client: OkHttpClient, request: Request, seconds: Long = 30): Int =
    client.newCall(request).apply { timeout().timeout(seconds, TimeUnit.SECONDS) }.execute().use {
      it.body?.string()
      it.code
    }

  private fun at(addresses: List<InetAddress>) = object : Dns {
    override fun lookup(hostname: String): List<InetAddress> = addresses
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
    val dual = client.newBuilder().dns(at(addresses)).build()
    server.enqueue(MockResponse().setBody("{}"))

    assertEquals(200, send(dual, refresh()))
    assertEquals(1, server.requestCount)

    // Why retryOnConnectionFailure is not simply off.
    val off = dual.newBuilder().retryOnConnectionFailure(false).connectionPool(ConnectionPool()).build()
    repeat(3) { assertThrows(IOException::class.java) { send(off, get()) } }
    assertEquals(1, server.requestCount)
  }

  @Test
  fun aServerIsReachedWhenItsFirstAddressSaysNothing() {
    val silent = InetAddress.getByName("::1")
    // Its queue full, it leaves a connection unanswered, as an address behind a firewall does.
    ServerSocket(server.port, 1, silent).use {
      val waiting = mutableListOf<Socket>()
      try {
        while (true) {
          val socket = Socket()
          waiting += socket
          socket.connect(InetSocketAddress(silent, server.port), 300)
        }
      } catch (_: SocketTimeoutException) {
        // Full: this one was not answered.
      }

      val addresses = listOf(silent, InetAddress.getByName("127.0.0.1"))
      val dual = client.newBuilder().dns(at(addresses)).build()
      server.enqueue(MockResponse().setBody("{}"))

      // Well before the app gives up, 15 seconds at the soonest.
      val started = System.nanoTime()
      assertEquals(200, send(dual, refresh(), seconds = 10))
      assertTrue(TimeUnit.NANOSECONDS.toSeconds(System.nanoTime() - started) < 10)
      assertEquals(1, server.requestCount)

      waiting.forEach(Socket::close)
    }
  }

  /** The app's client over HTTP/2, with no TLS. */
  private fun overHttp2(pingMillis: Long): OkHttpClient = client.newBuilder()
    .protocols(listOf(Protocol.H2_PRIOR_KNOWLEDGE))
    .pingInterval(pingMillis, TimeUnit.MILLISECONDS)
    .dns(at(listOf(InetAddress.getByName("127.0.0.1"))))
    .build()

  private fun silentLine(pingMillis: Long, test: (OkHttpClient, Line, Request) -> Unit) {
    val http2 = MockWebServer()
    http2.protocols = listOf(Protocol.H2_PRIOR_KNOWLEDGE)
    http2.start(InetAddress.getByName("127.0.0.1"), 0)
    Line(http2.port).use { line ->
      val request = Request.Builder().url("http://localhost:${line.port}/api/v1/me").build()
      repeat(3) { http2.enqueue(MockResponse().setBody("{}")) }
      val over = overHttp2(pingMillis)
      assertEquals(200, send(over, request, seconds = 5))
      test(over, line, request)
      over.connectionPool.evictAll()
    }
    http2.shutdown()
  }

  @Test
  fun aSilentHttp2ConnectionIsDroppedAndTheNextRequestOpensANewOne() {
    assertEquals(15_000, client.pingIntervalMillis)

    silentLine(pingMillis = 200) { over, line, request ->
      // As the event stream does, a request holds the connection while it goes silent.
      line.cut()
      val stream = over.newCall(request.newBuilder().post(ByteArray(1).toRequestBody()).build())
      assertThrows(IOException::class.java) { stream.apply { timeout().timeout(5, TimeUnit.SECONDS) }.execute() }

      assertEquals(200, send(over, request, seconds = 5))
      assertEquals(2, line.connections)
    }
  }

  @Test
  fun withNoPingEveryRequestKeepsUsingTheSilentConnection() {
    silentLine(pingMillis = 0) { over, line, request ->
      line.cut()
      repeat(2) { assertThrows(IOException::class.java) { send(over, request, seconds = 1) } }
      assertEquals(1, line.connections)
    }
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

/**
 * Stands between the app and a server, and can go silent, as a phone's network does: the
 * connections there are stay open, and nothing passes on them any more. New ones work.
 */
private class Line(private val to: Int) : AutoCloseable {
  private val from = ServerSocket(0, 50, InetAddress.getByName("127.0.0.1"))
  private val sockets = Collections.synchronizedList(mutableListOf<Socket>())
  private val open = Collections.synchronizedList(mutableListOf<AtomicBoolean>())

  val port: Int get() = from.localPort
  val connections: Int get() = open.size

  init {
    thread(isDaemon = true) {
      while (!from.isClosed) {
        val app = runCatching { from.accept() }.getOrNull() ?: break
        val server = Socket(InetAddress.getByName("127.0.0.1"), to)
        val passes = AtomicBoolean(true)
        open += passes
        sockets += listOf(app, server)
        pass(app, server, passes)
        pass(server, app, passes)
      }
    }
  }

  fun cut() = open.forEach { it.set(false) }

  private fun pass(a: Socket, b: Socket, passes: AtomicBoolean) = thread(isDaemon = true) {
    runCatching {
      val bytes = ByteArray(8192)
      while (true) {
        val n = a.getInputStream().read(bytes)
        if (n < 0) break
        if (passes.get()) b.getOutputStream().apply { write(bytes, 0, n) }.flush()
      }
      if (passes.get()) b.close()
    }
  }

  override fun close() {
    from.close()
    sockets.forEach(Socket::close)
  }
}
