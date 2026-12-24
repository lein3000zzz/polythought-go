package com.example.pushproof

import android.util.Log
import java.io.File
import java.util.concurrent.LinkedBlockingQueue
import org.unifiedpush.android.connector.FailedReason
import org.unifiedpush.android.connector.PushService
import org.unifiedpush.android.connector.data.PushEndpoint
import org.unifiedpush.android.connector.data.PushMessage

sealed interface Event {
  data class Endpoint(
    val instance: String,
    val url: String,
    val p256dh: String,
    val auth: String,
    val temporary: Boolean,
  ) : Event

  data class Message(val instance: String, val text: String, val decrypted: Boolean) : Event

  data class Failed(val instance: String, val reason: String) : Event

  data class Unregistered(val instance: String) : Event
}

/** Keeps what comes: for the test in a queue, and for after the process died in a file. */
class ProofPushService : PushService() {
  override fun onNewEndpoint(endpoint: PushEndpoint, instance: String) {
    val keys = endpoint.pubKeySet
    events += Event.Endpoint(instance, endpoint.url, keys?.pubKey ?: "", keys?.auth ?: "", endpoint.temporary)
  }

  override fun onMessage(message: PushMessage, instance: String) {
    val text = if (message.decrypted) message.content.decodeToString() else ""
    events += Event.Message(instance, text, message.decrypted)
    File(filesDir, "received").appendText("$instance decrypted=${message.decrypted} $text\n")
    Log.i("PROOF", "service: $instance decrypted=${message.decrypted}")
  }

  override fun onRegistrationFailed(reason: FailedReason, instance: String) {
    events += Event.Failed(instance, reason.name)
  }

  override fun onUnregistered(instance: String) {
    events += Event.Unregistered(instance)
  }

  companion object {
    val events = LinkedBlockingQueue<Event>()
  }
}
