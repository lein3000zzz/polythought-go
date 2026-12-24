import { requireNativeModule } from 'expo'

/** What the prompt before a signature says. */
export type PromptText = {
  title: string
  subtitle?: string
  /** The cancel button's label, where the prompt has one of its own. */
  cancel: string
}

type DeviceKeyModule = {
  createKey(alias: string): Promise<string>
  sign(alias: string, message: string, text: PromptText): Promise<string>
  deleteKey(alias: string): Promise<void>
  hasKey(alias: string): Promise<boolean>
}

/**
 * Each account's signing key, in the Android Keystore (android/…/DeviceKeyModule.kt).
 * Errors carry a code: ERR_NO_SCREEN_LOCK, ERR_KEY_NOT_FOUND, ERR_KEY_INVALIDATED,
 * ERR_CANCELLED, ERR_LOCKOUT, ERR_TIMEOUT, ERR_AUTH_FAILED or ERR_SIGN_FAILED.
 */
export const DeviceKey = requireNativeModule<DeviceKeyModule>('PolythoughtDeviceKey')
