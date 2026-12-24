package dev.lein3000.polythought.devicekey

import android.security.keystore.KeyProperties
import androidx.biometric.BiometricManager.Authenticators
import androidx.biometric.BiometricPrompt

/**
 * How a signing key is guarded, decided from the Android version and what the phone has
 * set up. Kept apart from the keystore so it can be tested on the JVM.
 *
 * Android 11 and newer guard each use of the key with a strong biometric or the screen
 * lock. Android 10 can guard each use with a strong biometric only: a phone with one gets
 * that. One without gets a key that works for [CREDENTIAL_WINDOW_SECONDS] after the
 * screen lock or a biometric, asked for just before each signature, as Android 10 has no
 * other way to take the screen lock for a key.
 *
 * Android ends a key as the phone's biometrics change only when a biometric alone unlocks
 * it. One the screen lock unlocks too stays: whoever adds a fingerprint knew the screen
 * lock, which the key takes anyway.
 */
object KeyPolicy {
  /**
   * The aliases the app makes its keys under. The app's other keys in the keystore, such
   * as SecureStore's, are not this module's to use or delete.
   */
  private val ACCOUNT_ALIAS = Regex("^polythought-account-[A-Za-z0-9_-]{1,64}$")

  fun isAccountAlias(alias: String): Boolean = ACCOUNT_ALIAS.matches(alias)

  /** How long a key on Android 10 with no strong biometric works after the screen lock. */
  const val CREDENTIAL_WINDOW_SECONDS = 10

  /** What a new key asks for. */
  data class NewKey(
    /** The user proves themselves for each signature, through the key itself. */
    val perUse: Boolean,
    /** Android 11 and newer: what may unlock it (KeyProperties.AUTH_*). */
    val authTypes: Int,
    /** Android 10: -1 for each use, else the seconds it works after the screen lock. */
    val validitySeconds: Int,
  )

  fun newKey(sdk: Int, strongBiometric: Boolean): NewKey = when {
    sdk >= 30 -> NewKey(
      perUse = true,
      authTypes = KeyProperties.AUTH_BIOMETRIC_STRONG or KeyProperties.AUTH_DEVICE_CREDENTIAL,
      validitySeconds = 0,
    )
    strongBiometric -> NewKey(perUse = true, authTypes = 0, validitySeconds = -1)
    else -> NewKey(perUse = false, authTypes = 0, validitySeconds = CREDENTIAL_WINDOW_SECONDS)
  }

  /** How the prompt before a signature unlocks the key. */
  data class Prompt(
    /** The androidx.biometric authenticators the prompt offers. */
    val authenticators: Int,
    /** The signature goes through the prompt, as a key for each use needs. */
    val withCrypto: Boolean,
    /** A prompt without the screen lock needs a button of its own to cancel. */
    val needsCancelButton: Boolean,
  )

  fun prompt(sdk: Int, perUseKey: Boolean): Prompt = when {
    sdk >= 30 -> Prompt(
      authenticators = Authenticators.BIOMETRIC_STRONG or Authenticators.DEVICE_CREDENTIAL,
      withCrypto = perUseKey,
      needsCancelButton = false,
    )
    perUseKey -> Prompt(authenticators = Authenticators.BIOMETRIC_STRONG, withCrypto = true, needsCancelButton = true)
    // Android 10 takes the screen lock only beside a weak biometric.
    else -> Prompt(
      authenticators = Authenticators.BIOMETRIC_WEAK or Authenticators.DEVICE_CREDENTIAL,
      withCrypto = false,
      needsCancelButton = false,
    )
  }

  /** The error code JavaScript sees for a prompt that ended with an error. */
  fun promptError(code: Int): String = when (code) {
    BiometricPrompt.ERROR_USER_CANCELED,
    BiometricPrompt.ERROR_NEGATIVE_BUTTON,
    BiometricPrompt.ERROR_CANCELED -> "ERR_CANCELLED"
    BiometricPrompt.ERROR_LOCKOUT,
    BiometricPrompt.ERROR_LOCKOUT_PERMANENT -> "ERR_LOCKOUT"
    BiometricPrompt.ERROR_NO_BIOMETRICS,
    BiometricPrompt.ERROR_NO_DEVICE_CREDENTIAL,
    BiometricPrompt.ERROR_HW_NOT_PRESENT,
    BiometricPrompt.ERROR_HW_UNAVAILABLE -> "ERR_NO_SCREEN_LOCK"
    BiometricPrompt.ERROR_TIMEOUT -> "ERR_TIMEOUT"
    else -> "ERR_AUTH_FAILED"
  }
}
