import type { ExpoConfig } from 'expo/config'

// The app's whole native configuration: android/ is generated from this by
// `expo prebuild` and never committed.

/** The version a build without one is: what a developer's builds say. */
export const devVersion = '0.0.0-dev'

// Minor and patch below 100 each, so each keeps digits of its own in the code.
const semver = /^(\d{1,3})\.(\d{1,2})\.(\d{1,2})(?:-([0-9A-Za-z.-]+))?$/

/**
 * Android's versionCode for a version, which must grow with each release: 1.2.3 is
 * 1020399, and its pre-releases come before it, 1.2.3-beta.4 as 1020304. A version
 * Android could not order, such as this checkout's own, is 1.
 */
export function versionCode(version: string): number {
  const m = semver.exec(version)
  if (!m) return 1

  const [, major, minor, patch, pre] = m
  const release = (Number(major) * 10_000 + Number(minor) * 100 + Number(patch)) * 100

  if (pre === undefined) return release + 99
  if (pre === 'dev') return 1

  // The last number of a pre-release orders it: beta.4, rc.1. Without one, it is the first.
  const n = /(\d+)$/.exec(pre)
  return release + Math.min(n ? Number(n[1]) : 0, 98)
}

/** The version the release workflow gives, else this checkout's. */
export function appVersion(env: Record<string, string | undefined>): string {
  const v = env.POLYTHOUGHT_APP_VERSION?.trim().replace(/^v/, '')
  return v ? v : devVersion
}

// The release workflow sets POLYTHOUGHT_APP_VERSION to the server's version it ships with.
const version = appVersion(process.env)

const geist = (weight: number, face: string) => ({
  path: `node_modules/@expo-google-fonts/geist/${face}/Geist_${face}.ttf`,
  weight,
})

const config: ExpoConfig = {
  name: 'Polythought',
  slug: 'polythought',
  version,
  // Links such as polythought://pair?server=…&code=…, the QR code Settings, Devices shows.
  scheme: 'polythought',
  orientation: 'portrait',
  icon: './assets/icon.png',
  userInterfaceStyle: 'automatic',
  platforms: ['android'],
  android: {
    package: 'dev.lein3000.polythought',
    versionCode: versionCode(version),
    adaptiveIcon: {
      foregroundImage: './assets/adaptive-icon.png',
      monochromeImage: './assets/adaptive-icon-monochrome.png',
      backgroundColor: '#171717',
    },
    // Nothing of an account goes to Google's backups: its tokens are tied to this phone's
    // keystore, and the cached data is the account's own.
    allowBackup: false,
    // The microphone and pictures are not the app's: the camera only reads QR codes.
    blockedPermissions: [
      'android.permission.RECORD_AUDIO',
      'android.permission.READ_EXTERNAL_STORAGE',
      'android.permission.WRITE_EXTERNAL_STORAGE',
      'android.permission.SYSTEM_ALERT_WINDOW',
    ],
  },
  plugins: [
    'expo-router',
    [
      'expo-build-properties',
      {
        android: {
          minSdkVersion: 29,
          // http is allowed only to this phone or a private address, which the app checks
          // as an account is added (src/accounts/server.ts). Android cannot limit cleartext
          // by address range, so it is on, and every other address must be https.
          usesCleartextTraffic: true,
        },
      },
    ],
    ['expo-secure-store', { configureAndroidBackup: false }],
    'expo-local-authentication',
    [
      'expo-camera',
      {
        recordAudioAndroid: false,
        microphonePermission: false,
        barcodeScannerEnabled: true,
      },
    ],
    [
      'expo-splash-screen',
      {
        image: './assets/splash.png',
        imageWidth: 96,
        backgroundColor: '#ffffff',
        dark: { image: './assets/splash-dark.png', backgroundColor: '#0a0a0a' },
      },
    ],
    [
      'expo-font',
      {
        android: {
          fonts: [
            {
              fontFamily: 'Geist',
              fontDefinitions: [
                geist(400, '400Regular'),
                geist(500, '500Medium'),
                geist(600, '600SemiBold'),
                geist(700, '700Bold'),
              ],
            },
          ],
        },
      },
    ],
  ],
  experiments: {
    typedRoutes: true,
  },
}

export default config
