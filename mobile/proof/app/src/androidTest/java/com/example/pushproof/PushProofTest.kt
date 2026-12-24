package com.example.pushproof

import android.util.Log
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import java.io.File
import java.security.KeyPair
import java.util.concurrent.TimeUnit
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.unifiedpush.android.connector.UnifiedPush

/**
 * Two accounts on two servers, as the app has them: two instances, each registered with the
 * key of its own server, and real messages through Google to each.
 */
@RunWith(AndroidJUnit4::class)
class PushProofTest {
  private val context = InstrumentationRegistry.getInstrumentation().targetContext

  private class Target(val instance: String, val key: KeyPair, val endpoint: Event.Endpoint)

  private fun say(line: String) = Log.i("PROOF", line)

  private fun next(seconds: Long): Event? = ProofPushService.events.poll(seconds, TimeUnit.SECONDS)

  private fun register(instance: String, key: KeyPair): Target {
    for (attempt in 1..12) {
      UnifiedPush.register(context, instance, vapid = WebPush.b64(WebPush.point(key)))
      when (val e = next(30)) {
        is Event.Endpoint -> {
          assertEquals(instance, e.instance)
          say("register $instance: endpoint after $attempt tries, at ${e.url.substringBeforeLast('/')}, ${e.url.length} characters, temporary=${e.temporary}")
          return Target(instance, key, e)
        }
        else -> {
          say("register $instance, try $attempt: $e")
          Thread.sleep(10_000)
        }
      }
    }
    throw AssertionError("no endpoint for $instance")
  }

  private fun sealed(to: Target, text: String) = WebPush.encrypt(text, to.endpoint.p256dh, to.endpoint.auth)

  private fun send(what: String, to: Target, text: String, authorization: String?): Int {
    val (status, said) = WebPush.send(to.endpoint.url, sealed(to, text), authorization)
    say("$what: HTTP $status $said")
    return status
  }

  private fun assertArrives(to: Target, text: String) {
    val started = System.nanoTime()
    val e = next(60)
    say("  arrived: $e after ${TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - started)} ms")
    assertEquals(Event.Message(to.instance, text, decrypted = true), e)
  }

  private fun assertNothing(seconds: Long) {
    val e = next(seconds)
    say("  nothing for $seconds s: ${e == null}")
    assertNull(e)
  }

  @Test
  fun twoInstancesWithTwoKeysEachGetOnlyTheirOwn() {
    val distributors = UnifiedPush.getDistributors(context)
    say("distributors: $distributors, chosen without asking: ${UnifiedPush.getSavedDistributor(context)}")
    assertEquals(listOf(context.packageName), distributors)
    assertNull(UnifiedPush.getSavedDistributor(context))
    UnifiedPush.saveDistributor(context, context.packageName)

    val a = register("account-a", WebPush.newKey())
    val b = register("account-b", WebPush.newKey())
    assertTrue(a.endpoint.url.startsWith("https://fcm.googleapis.com/fcm/send/"))
    assertTrue(b.endpoint.url.startsWith("https://fcm.googleapis.com/fcm/send/"))
    assertNotEquals(a.endpoint.url, b.endpoint.url)
    assertNotEquals(a.endpoint.p256dh, b.endpoint.p256dh)

    // With no contact in the token.
    assertEquals(201, send("to a, its key, no sub", a, "one for a", WebPush.authorization(a.key)))
    assertArrives(a, "one for a")
    assertEquals(201, send("to b, its key, no sub", b, "one for b", WebPush.authorization(b.key)))
    assertArrives(b, "one for b")
    assertNothing(10)

    val withSub = send("to a, its key, with sub", a, "two for a", WebPush.authorization(a.key, "mailto:push@example.com"))
    say("  with sub: $withSub")
    if (withSub in 200..299) assertArrives(a, "two for a")

    // What another server, or anyone who learns the endpoint, could try.
    val other = send("to a, b's key", a, "forged", WebPush.authorization(b.key))
    assertTrue("another key was taken: $other", other in 400..499)
    val none = send("to a, no key", a, "forged", null)
    assertTrue("no key was taken: $none", none in 400..499)
    assertNothing(20)

    // Encrypted to b's keys and sent to a: it arrives, and must not pass for a message.
    val (crossed, said) = WebPush.send(a.endpoint.url, sealed(b, "crossed"), WebPush.authorization(a.key))
    say("to a, sealed for b: HTTP $crossed $said")
    val e = next(60) as Event.Message?
    say("  arrived: instance=${e?.instance} decrypted=${e?.decrypted}")
    assertEquals("account-a", e?.instance)
    assertEquals(false, e?.decrypted)

    // Registering again, with the same key and with another: what the app does at start, and
    // when a server changes its key.
    val same = register("account-a", a.key)
    say("a again, same key: same endpoint=${same.endpoint.url == a.endpoint.url} same p256dh=${same.endpoint.p256dh == a.endpoint.p256dh}")
    val changed = register("account-a", WebPush.newKey())
    say("a again, another key: same endpoint=${changed.endpoint.url == a.endpoint.url} same p256dh=${changed.endpoint.p256dh == a.endpoint.p256dh}")
    assertEquals(201, send("to a, its new key", changed, "three for a", WebPush.authorization(changed.key)))
    assertArrives(changed, "three for a")
    say("to a's old endpoint, old key: ${send("old", same, "old", WebPush.authorization(a.key))}")
    say("  arrived: ${next(20)}")

    // One leaves, the other stays.
    UnifiedPush.unregister(context, "account-a")
    Thread.sleep(10_000)
    say("after unregistering a: event ${next(1)}, chosen ${UnifiedPush.getSavedDistributor(context)}")
    val gone = send("to a, unregistered", changed, "late", WebPush.authorization(changed.key))
    say("  unregistered: $gone")
    assertNothing(20)
    assertEquals(201, send("to b, still there", b, "two for b", WebPush.authorization(b.key)))
    assertArrives(b, "two for b")

    // For the shell: a request to send once this process is dead.
    val dir = File(context.filesDir, "dead").apply { mkdirs() }
    File(dir, "url").writeText(b.endpoint.url)
    File(dir, "authorization").writeText(WebPush.authorization(b.key))
    File(dir, "body").writeBytes(sealed(b, "to a dead process"))
    say("PASSED")
  }
}
