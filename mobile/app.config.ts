import type { ExpoConfig } from 'expo/config'

// The app's whole native configuration: android/ is generated from this by
// `expo prebuild` and never committed.

/** The version a build without one is: what a developer's builds say. */
export const devVersion = '0.0.0-dev'

// Minor and patch below 100 each, so each keeps digits of its own in the code.
const semver = /^(\d{1,3})\.(\d{1,2})\.(\d{1,2})(?:-([0-9A-Za-z.-]+))?$/

// The kinds of pre-release in the order they come, each with 33 codes of its own.
const kinds = ['alpha', 'beta', 'rc']
const perKind = 33

/**
 * Android's versionCode for a version, which must grow with each release: 1.2.3 is
 * 1020399, and its pre-releases come before it, alpha, beta, then rc: 1.2.3-beta.4 is
 * 1020337 and 1.2.3-rc.1 is 1020367. This checkout's own version is 1. A version it cannot
 * order stops the build, as Android would refuse the update, or take an older one for it.
 */
export function versionCode(version: string): number {
  if (version === devVersion) return 1

  const m = semver.exec(version)
  if (!m) throw new Error(`${version} is not a version such as 1.2.3 or 1.2.3-beta.4`)

  const [, major, minor, patch, pre] = m
  const release = (Number(major) * 10_000 + Number(minor) * 100 + Number(patch)) * 100
  if (pre === undefined) return release + 99

  const p = /^([a-z]+)(?:\.(\d+))?$/.exec(pre)
  const kind = kinds.indexOf(p?.[1] ?? '')
  const n = Number(p?.[2] ?? 0)
  if (kind < 0 || n >= perKind) {
    throw new Error(`${version} is not alpha, beta or rc with a number below ${perKind}`)
  }

  return release + kind * perKind + n
}

/** The version the release workflow gives, else this checkout's. */
export function appVersion(env: Record<string, string | undefined>): string {
  const v = env.POLYTHOUGHT_APP_VERSION?.trim().replace(/^v/, '')
  return v ? v : devVersion
}

// The release workflow sets POLYTHOUGHT_APP_VERSION to the server's version it ships with.
const version = appVersion(process.env)

// Set by `make mobile-release`: the APK of a release, which is signed after it is built. Any
// other build has the debug key, and says so.
const release = process.env.POLYTHOUGHT_APP_RELEASE === '1'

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
    // Not the app's, whatever a package may ask for.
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
    './plugins/noDataTransfer.js',
    ['./plugins/signing.js', { release }],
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
  // Shown at Settings, About.
  extra: release ? {} : { signedWith: 'debug key' },
  experiments: {
    typedRoutes: true,
  },
}

export default config
