package dev.lein3000.polythought.devicekey

import java.security.PrivateKey
import java.security.PublicKey
import java.security.Signature
import java.util.Base64

/**
 * The parts of signing that need no keystore: what the server takes a key and a signature
 * as. Kept apart so they can be tested on the JVM with a key made in software.
 */
object Signer {
  /** The signature algorithm: ECDSA on P-256 with SHA-256, its signature ASN.1 DER. */
  const val ALGORITHM = "SHA256withECDSA"

  /** A public key as the server's signingKey takes it: SPKI DER, in standard base64. */
  fun encodePublicKey(key: PublicKey): String = Base64.getEncoder().encodeToString(key.encoded)

  /** Standard base64 of the bytes to sign, as JavaScript sends them. */
  fun decodeMessage(base64: String): ByteArray = try {
    Base64.getDecoder().decode(base64)
  } catch (e: IllegalArgumentException) {
    throw IllegalArgumentException("the bytes to sign are not standard base64", e)
  }

  /** A signature not yet started, for a key to start. */
  fun newSignature(): Signature = Signature.getInstance(ALGORITHM)

  /** Signs with a signature already started, as a key for each use gives it back. */
  fun finish(signature: Signature, message: ByteArray): String {
    signature.update(message)
    return Base64.getEncoder().encodeToString(signature.sign())
  }

  /** Starts and signs at once, for a key that needs no prompt in between. */
  fun sign(key: PrivateKey, message: ByteArray): String {
    val signature = newSignature()
    signature.initSign(key)
    return finish(signature, message)
  }
}
