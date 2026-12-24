package dev.lein3000.polythought.devicekey

import android.security.keystore.KeyProperties
import androidx.biometric.BiometricManager.Authenticators
import androidx.biometric.BiometricPrompt
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class KeyPolicyTest {
  @Test
  fun android11AndNewerAskForEachUseByBiometricOrScreenLock() {
    for (sdk in listOf(30, 35)) {
      for (strong in listOf(true, false)) {
        val key = KeyPolicy.newKey(sdk, strong)
        assertTrue(key.perUse)
        assertEquals(0, key.validitySeconds)
        assertEquals(KeyProperties.AUTH_BIOMETRIC_STRONG or KeyProperties.AUTH_DEVICE_CREDENTIAL, key.authTypes)
      }
    }
  }

  @Test
  fun android10WithAStrongBiometricAsksForEachUse() {
    val key = KeyPolicy.newKey(29, strongBiometric = true)
    assertTrue(key.perUse)
    assertEquals(-1, key.validitySeconds)
  }

  @Test
  fun android10WithoutOneWorksBrieflyAfterTheScreenLock() {
    val key = KeyPolicy.newKey(29, strongBiometric = false)
    assertFalse(key.perUse)
    assertEquals(KeyPolicy.CREDENTIAL_WINDOW_SECONDS, key.validitySeconds)
  }

  @Test
  fun promptsMatchTheKeys() {
    val newer = KeyPolicy.prompt(31, perUseKey = true)
    assertEquals(Authenticators.BIOMETRIC_STRONG or Authenticators.DEVICE_CREDENTIAL, newer.authenticators)
    assertTrue(newer.withCrypto)
    // A prompt that offers the screen lock may not have a cancel button of its own.
    assertFalse(newer.needsCancelButton)

    val biometric = KeyPolicy.prompt(29, perUseKey = true)
    assertEquals(Authenticators.BIOMETRIC_STRONG, biometric.authenticators)
    assertTrue(biometric.withCrypto)
    assertTrue(biometric.needsCancelButton)

    val credential = KeyPolicy.prompt(29, perUseKey = false)
    assertEquals(Authenticators.BIOMETRIC_WEAK or Authenticators.DEVICE_CREDENTIAL, credential.authenticators)
    assertFalse(credential.withCrypto)
    assertFalse(credential.needsCancelButton)
  }

  @Test
  fun promptErrorsHaveCodesForTheApp() {
    assertEquals("ERR_CANCELLED", KeyPolicy.promptError(BiometricPrompt.ERROR_USER_CANCELED))
    assertEquals("ERR_CANCELLED", KeyPolicy.promptError(BiometricPrompt.ERROR_NEGATIVE_BUTTON))
    assertEquals("ERR_LOCKOUT", KeyPolicy.promptError(BiometricPrompt.ERROR_LOCKOUT_PERMANENT))
    assertEquals("ERR_NO_SCREEN_LOCK", KeyPolicy.promptError(BiometricPrompt.ERROR_NO_DEVICE_CREDENTIAL))
    assertEquals("ERR_TIMEOUT", KeyPolicy.promptError(BiometricPrompt.ERROR_TIMEOUT))
    assertEquals("ERR_AUTH_FAILED", KeyPolicy.promptError(BiometricPrompt.ERROR_VENDOR))
  }

  @Test
  fun onlyTheAppsAccountAliasesAreTaken() {
    assertTrue(KeyPolicy.isAccountAlias("polythought-account-k3x9_a-1"))
    assertFalse(KeyPolicy.isAccountAlias("polythought-account-"))
    assertFalse(KeyPolicy.isAccountAlias("expo-secure-store-key"))
    assertFalse(KeyPolicy.isAccountAlias("polythought-account-a/b"))
    assertFalse(KeyPolicy.isAccountAlias("polythought-account-" + "a".repeat(65)))
  }
}
