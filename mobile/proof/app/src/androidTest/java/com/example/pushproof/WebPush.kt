package com.example.pushproof

import java.math.BigInteger
import java.net.HttpURLConnection
import java.net.URL
import java.security.KeyFactory
import java.security.KeyPair
import java.security.KeyPairGenerator
import java.security.SecureRandom
import java.security.Signature
import java.security.interfaces.ECPrivateKey
import java.security.interfaces.ECPublicKey
import java.security.spec.ECGenParameterSpec
import java.security.spec.ECPoint
import java.security.spec.ECPublicKeySpec
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.KeyAgreement
import javax.crypto.Mac
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

/** What a server does to send a Web Push message: RFC 8291 for the body, RFC 8292 for who sends it. */
object WebPush {
  fun b64(b: ByteArray): String = Base64.getUrlEncoder().withoutPadding().encodeToString(b)
  private fun unb64(s: String): ByteArray = Base64.getUrlDecoder().decode(s)

  fun newKey(): KeyPair = KeyPairGenerator.getInstance("EC").apply {
    initialize(ECGenParameterSpec("secp256r1"))
  }.generateKeyPair()

  private fun fixed(n: BigInteger): ByteArray {
    val b = n.toByteArray()
    return if (b.size > 32) b.copyOfRange(b.size - 32, b.size) else ByteArray(32 - b.size) + b
  }

  fun point(key: KeyPair): ByteArray {
    val w = (key.public as ECPublicKey).w
    return byteArrayOf(4) + fixed(w.affineX) + fixed(w.affineY)
  }

  private fun hmac(key: ByteArray, data: ByteArray): ByteArray =
    Mac.getInstance("HmacSHA256").apply { init(SecretKeySpec(key, "HmacSHA256")) }.doFinal(data)

  fun encrypt(text: String, p256dh: String, auth: String): ByteArray {
    val theirs = unb64(p256dh)
    val own = newKey()
    val public = KeyFactory.getInstance("EC").generatePublic(
      ECPublicKeySpec(
        ECPoint(BigInteger(1, theirs.copyOfRange(1, 33)), BigInteger(1, theirs.copyOfRange(33, 65))),
        (own.public as ECPublicKey).params,
      ),
    )
    val shared = KeyAgreement.getInstance("ECDH").apply {
      init(own.private)
      doPhase(public, true)
    }.generateSecret()

    val ownPoint = point(own)
    val prk = hmac(unb64(auth), shared)
    val ikm = hmac(prk, "WebPush: info".toByteArray() + 0 + theirs + ownPoint + 1)
    val salt = ByteArray(16).also { SecureRandom().nextBytes(it) }
    val content = hmac(salt, ikm)
    val key = hmac(content, "Content-Encoding: aes128gcm".toByteArray() + 0 + 1).copyOf(16)
    val nonce = hmac(content, "Content-Encoding: nonce".toByteArray() + 0 + 1).copyOf(12)

    val sealed = Cipher.getInstance("AES/GCM/NoPadding").apply {
      init(Cipher.ENCRYPT_MODE, SecretKeySpec(key, "AES"), GCMParameterSpec(128, nonce))
    }.doFinal(text.toByteArray() + 2)

    return salt + byteArrayOf(0, 0, 16, 0) + 65 + ownPoint + sealed
  }

  /** Authorization, signed with ES256. sub, a contact, is left out unless given. */
  fun authorization(key: KeyPair, sub: String? = null): String {
    val exp = System.currentTimeMillis() / 1000 + 12 * 3600
    val claims = """{"aud":"https://fcm.googleapis.com","exp":$exp${sub?.let { ",\"sub\":\"$it\"" } ?: ""}}"""
    val signed = b64("""{"typ":"JWT","alg":"ES256"}""".toByteArray()) + "." + b64(claims.toByteArray())
    val der = Signature.getInstance("SHA256withECDSA").apply {
      initSign(key.private as ECPrivateKey)
      update(signed.toByteArray())
    }.sign()

    // DER to the two numbers side by side, as a JWT has them.
    val rLength = der[3].toInt()
    val r = BigInteger(der.copyOfRange(4, 4 + rLength))
    val s = BigInteger(der.copyOfRange(6 + rLength, der.size))
    return "vapid t=$signed.${b64(fixed(r) + fixed(s))}, k=${b64(point(key))}"
  }

  /** The status, and what the push service says of it. */
  fun send(endpoint: String, body: ByteArray, authorization: String?): Pair<Int, String> {
    val c = URL(endpoint).openConnection() as HttpURLConnection
    c.requestMethod = "POST"
    c.doOutput = true
    c.connectTimeout = 15_000
    c.readTimeout = 15_000
    c.setRequestProperty("TTL", "300")
    c.setRequestProperty("Urgency", "high")
    c.setRequestProperty("Content-Encoding", "aes128gcm")
    c.setRequestProperty("Content-Type", "application/octet-stream")
    authorization?.let { c.setRequestProperty("Authorization", it) }
    c.outputStream.use { it.write(body) }
    val status = c.responseCode
    val said = (if (status < 400) c.inputStream else c.errorStream)?.use { it.readBytes().decodeToString() }
    return status to (said ?: "").replace(Regex("\\s+"), " ").take(300)
  }
}
