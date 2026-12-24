package dev.lein3000.polythought.devicekey

import android.app.KeyguardManager
import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyInfo
import android.security.keystore.KeyPermanentlyInvalidatedException
import android.security.keystore.KeyProperties
import android.security.keystore.StrongBoxUnavailableException
import androidx.biometric.BiometricManager
import androidx.biometric.BiometricManager.Authenticators
import androidx.biometric.BiometricPrompt
import androidx.core.content.ContextCompat
import androidx.fragment.app.FragmentActivity
import expo.modules.kotlin.Promise
import expo.modules.kotlin.exception.CodedException
import expo.modules.kotlin.exception.Exceptions
import expo.modules.kotlin.functions.Queues
import expo.modules.kotlin.modules.Module
import expo.modules.kotlin.modules.ModuleDefinition
import expo.modules.kotlin.records.Field
import expo.modules.kotlin.records.Record
import java.security.KeyFactory
import java.security.KeyPair
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.PrivateKey
import java.security.spec.ECGenParameterSpec

/**
 * Each account's signing key, in the Android Keystore: an ECDSA P-256 key that never
 * leaves it, and signs only after the user proves themselves (KeyPolicy). The server
 * verifies what it signs against the public key the app registered at sign-in.
 */
class DeviceKeyModule : Module() {
  private val context: Context
    get() = appContext.reactContext ?: throw Exceptions.ReactContextLost()

  override fun definition() = ModuleDefinition {
    Name("PolythoughtDeviceKey")

    // Makes a new key under the alias, replacing one already there, and gives its public
    // key: SPKI DER in standard base64.
    AsyncFunction("createKey") { alias: String ->
      createKey(checkAlias(alias))
    }

    // Asks for a biometric or the screen lock, then signs the bytes (standard base64)
    // with SHA256withECDSA, giving the signature, ASN.1 DER in standard base64.
    AsyncFunction("sign") { alias: String, message: String, text: PromptText, promise: Promise ->
      sign(checkAlias(alias), Signer.decodeMessage(message), text, promise)
    }.runOnQueue(Queues.MAIN)

    AsyncFunction("deleteKey") { alias: String ->
      keyStore().deleteEntry(checkAlias(alias))
    }

    AsyncFunction("hasKey") { alias: String ->
      keyStore().containsAlias(checkAlias(alias))
    }
  }

  private fun createKey(alias: String): String {
    val keyguard = context.getSystemService(KeyguardManager::class.java)
    if (keyguard == null || !keyguard.isDeviceSecure) {
      throw DeviceKeyException("ERR_NO_SCREEN_LOCK", "This phone has no screen lock, which the key needs.")
    }

    val strongBiometric = BiometricManager.from(context)
      .canAuthenticate(Authenticators.BIOMETRIC_STRONG) == BiometricManager.BIOMETRIC_SUCCESS
    val policy = KeyPolicy.newKey(Build.VERSION.SDK_INT, strongBiometric)

    val store = keyStore()
    if (store.containsAlias(alias)) {
      store.deleteEntry(alias)
    }

    val strongBox = context.packageManager.hasSystemFeature(PackageManager.FEATURE_STRONGBOX_KEYSTORE)
    val pair = try {
      generate(alias, policy, strongBox)
    } catch (e: StrongBoxUnavailableException) {
      generate(alias, policy, strongBox = false)
    }

    return Signer.encodePublicKey(pair.public)
  }

  private fun generate(alias: String, policy: KeyPolicy.NewKey, strongBox: Boolean): KeyPair {
    val spec = KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_SIGN)
      .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
      .setDigests(KeyProperties.DIGEST_SHA256)
      .setUserAuthenticationRequired(true)
      .setInvalidatedByBiometricEnrollment(true)
      .setUnlockedDeviceRequired(true)
      .setIsStrongBoxBacked(strongBox)

    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
      spec.setUserAuthenticationParameters(policy.validitySeconds, policy.authTypes)
    } else {
      @Suppress("DEPRECATION")
      spec.setUserAuthenticationValidityDurationSeconds(policy.validitySeconds)
    }

    val generator = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, KEYSTORE)
    generator.initialize(spec.build())

    return generator.generateKeyPair()
  }

  private fun sign(alias: String, message: ByteArray, text: PromptText, promise: Promise) {
    val activity = appContext.currentActivity as? FragmentActivity
      ?: throw DeviceKeyException("ERR_NO_ACTIVITY", "The app is not in front to ask for the screen lock.")
    val key = keyStore().getKey(alias, null) as? PrivateKey
      ?: throw DeviceKeyException("ERR_KEY_NOT_FOUND", "This account's key is gone: sign in again.")

    val policy = KeyPolicy.prompt(Build.VERSION.SDK_INT, perUse(key))
    val signature = Signer.newSignature()

    if (policy.withCrypto) {
      try {
        signature.initSign(key)
      } catch (e: KeyPermanentlyInvalidatedException) {
        throw invalidated(e)
      }
    }

    val callback = object : BiometricPrompt.AuthenticationCallback() {
      override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
        try {
          val signed = if (policy.withCrypto) {
            val unlocked = result.cryptoObject?.signature
              ?: throw DeviceKeyException("ERR_SIGN_FAILED", "The prompt gave no signature back.")
            Signer.finish(unlocked, message)
          } else {
            Signer.sign(key, message)
          }
          promise.resolve(signed)
        } catch (e: KeyPermanentlyInvalidatedException) {
          promise.reject(invalidated(e))
        } catch (e: CodedException) {
          promise.reject(e)
        } catch (e: Exception) {
          promise.reject(DeviceKeyException("ERR_SIGN_FAILED", "The key could not sign.", e))
        }
      }

      override fun onAuthenticationError(errorCode: Int, errString: CharSequence) {
        promise.reject(DeviceKeyException(KeyPolicy.promptError(errorCode), errString.toString()))
      }

      // A finger not recognised: the prompt stays open for another try.
      override fun onAuthenticationFailed() = Unit
    }

    val info = BiometricPrompt.PromptInfo.Builder()
      .setTitle(text.title)
      .setAllowedAuthenticators(policy.authenticators)
      .setConfirmationRequired(true)
      .apply {
        text.subtitle?.let { setSubtitle(it) }
        if (policy.needsCancelButton) setNegativeButtonText(text.cancel)
      }
      .build()

    val prompt = BiometricPrompt(activity, ContextCompat.getMainExecutor(activity), callback)
    if (policy.withCrypto) {
      prompt.authenticate(info, BiometricPrompt.CryptoObject(signature))
    } else {
      prompt.authenticate(info)
    }
  }

  /** Whether the key asks for the user at each use, as KeyPolicy made it. */
  private fun perUse(key: PrivateKey): Boolean {
    val info = KeyFactory.getInstance(key.algorithm, KEYSTORE).getKeySpec(key, KeyInfo::class.java)
    @Suppress("DEPRECATION")
    return info.userAuthenticationValidityDurationSeconds <= 0
  }

  private fun invalidated(e: Exception) = DeviceKeyException(
    "ERR_KEY_INVALIDATED",
    "This account's key stopped working, as the phone's fingerprints or face changed: sign in again.",
    e,
  )

  private fun keyStore(): KeyStore = KeyStore.getInstance(KEYSTORE).apply { load(null) }

  companion object {
    private const val KEYSTORE = "AndroidKeyStore"

    fun checkAlias(alias: String): String {
      if (!KeyPolicy.isAccountAlias(alias)) {
        throw DeviceKeyException("ERR_BAD_ALIAS", "Not an alias of an account's key: $alias")
      }
      return alias
    }
  }
}

class PromptText : Record {
  @Field
  val title: String = "Confirm"

  @Field
  val subtitle: String? = null

  @Field
  val cancel: String = "Cancel"
}

class DeviceKeyException(code: String, message: String, cause: Throwable? = null) :
  CodedException(code, message, cause)
