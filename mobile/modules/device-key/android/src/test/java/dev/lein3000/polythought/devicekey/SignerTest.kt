package dev.lein3000.polythought.devicekey

import java.security.KeyFactory
import java.security.KeyPairGenerator
import java.security.Signature
import java.security.interfaces.ECPublicKey
import java.security.spec.ECGenParameterSpec
import java.security.spec.X509EncodedKeySpec
import java.util.Base64
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

// The keystore is not on the JVM: a key made in software stands in for it.
class SignerTest {
  private val pair = KeyPairGenerator.getInstance("EC").apply {
    initialize(ECGenParameterSpec("secp256r1"))
  }.generateKeyPair()

  // The step-up message's six lines, as the server's auth.StepUpMessage builds them.
  private val message = listOf(
    "polythought-step-up-v1",
    "https://polythought.example.com",
    "POST",
    "/api/v1/workflows/w1/run",
    "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
    "nonce",
  ).joinToString("\n").toByteArray(Charsets.UTF_8)

  @Test
  fun thePublicKeyIsSpkiDerInStandardBase64() {
    val encoded = Signer.encodePublicKey(pair.public)
    val der = Base64.getDecoder().decode(encoded)

    // A P-256 key in SPKI DER is 91 bytes, as the server's parser expects.
    assertEquals(91, der.size)
    val key = KeyFactory.getInstance("EC").generatePublic(X509EncodedKeySpec(der)) as ECPublicKey
    assertEquals(256, key.params.curve.field.fieldSize)
    assertEquals(pair.public, key)
  }

  @Test
  fun aSignatureVerifiesAgainstThePublicKey() {
    val signed = Signer.sign(pair.private, Signer.decodeMessage(Base64.getEncoder().encodeToString(message)))

    val verifier = Signature.getInstance("SHA256withECDSA")
    verifier.initVerify(pair.public)
    verifier.update(message)
    assertTrue(verifier.verify(Base64.getDecoder().decode(signed)))
  }

  @Test
  fun aSignatureStartedBeforeThePromptFinishesAfter() {
    // As a key for each use does it: started, then unlocked by the prompt, then signed.
    val started = Signer.newSignature().apply { initSign(pair.private) }
    val signed = Base64.getDecoder().decode(Signer.finish(started, message))

    assertTrue(verifies(message, signed))
    // It fits those bytes alone.
    assertFalse(verifies(message + byteArrayOf(0), signed))
  }

  private fun verifies(bytes: ByteArray, signature: ByteArray): Boolean {
    val verifier = Signature.getInstance("SHA256withECDSA")
    verifier.initVerify(pair.public)
    verifier.update(bytes)
    return verifier.verify(signature)
  }

  @Test
  fun bytesToSignMustBeStandardBase64() {
    assertThrows(IllegalArgumentException::class.java) { Signer.decodeMessage("not base64!") }
  }
}
