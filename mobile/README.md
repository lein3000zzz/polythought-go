# Polythought for Android

A companion to a Polythought server: watch your workflows and step in when you need to. The editor stays on the web.

It is a React Native app built with Expo. It needs Android 10 (API 29) or newer.

## Set up

You need:

- Node 22.13 or newer, and pnpm at the version `package.json` pins
- JDK 17, with `JAVA_HOME` set to it
- the Android SDK, with `ANDROID_HOME` set to it. Gradle downloads the platform, build tools and NDK it needs, once you accepted their licences with `sdkmanager --licenses`.

Run these from the repository's root:

```sh
make mobile-install   # the dependencies
make mobile-check     # types, lint, format, API types up to date, tests
make mobile-types     # after api/openapi.json changed
make mobile-build     # android/, the native modules' tests, and an APK to try on a phone
```

`mobile/android/` is generated from `app.config.ts` by `expo prebuild` and is not committed. Change `app.config.ts` or a module in `modules/`, never `android/`: `make mobile-build` makes it anew.

## Run it on an emulator

1. Make an emulator with a recent system image, and set a screen lock in its settings. Signing in needs one, for the account's signing key.
2. Start your server, and note its port.
3. From `mobile/`, run `pnpm android`. It builds and installs the app, and starts Metro, which gives the app its JavaScript.
4. In the app, type `http://10.0.2.2:<port>`: that is your computer, as the emulator sees it.

`FLAG_SECURE` keeps the app out of the app switcher, screenshots and recordings, so `adb exec-out screencap` gives a black picture. To take one, build without the `modules/secure-window` module, and do not commit that.

## Try it on a phone

`make mobile-build` leaves `android/app/build/outputs/apk/polythought-debug-key.apk`, and the Mobile job in CI keeps the same as the artifact `polythought-debug-key`. It is built as a release is, shrunk and with its JavaScript in it, so it runs by itself, without Metro. Install it with `adb install`, or copy it to the phone and open it.

It is not a release. It is signed with the debug key, which anyone has, so anyone could make an update to it that Android takes. Its file name, its version in Android's settings, and Settings, About in the app all say so. Android will not install the app over it once it is signed with another key: sign out in the app, then uninstall it first.

The build fails if the APK has no JavaScript, can be debugged, or is signed with another key than its name says.

The debug variant, which `pnpm android` builds, has no JavaScript of its own and needs Metro.

## Where things are

| Path                     | What it holds                                                                               |
| ------------------------ | ------------------------------------------------------------------------------------------- |
| `src/app/`               | The pages, one file each, by Expo Router. Every file here is a page, so tests go elsewhere. |
| `src/screens.test/`      | The pages' tests, and `app.test.tsx`, which runs the whole app through its router           |
| `src/accounts/`          | Accounts, sign-in, server addresses and pairing links                                       |
| `src/api/`               | The API's types, requests, token refresh and queries                                        |
| `src/live/`              | The server's event stream                                                                   |
| `src/lock/`              | The app lock                                                                                |
| `src/offline/`           | The data kept to show offline                                                               |
| `modules/device-key/`    | Each account's signing key, in the Android Keystore (Kotlin)                                |
| `modules/secure-window/` | `FLAG_SECURE` on the app's window (Kotlin)                                                  |
| `modules/http-client/`   | The HTTP client all requests go through (Kotlin)                                            |
| `modules/clock/`         | The phone's running time, for the lock (Kotlin)                                             |
| `modules/qr-scanner/`    | The camera view that reads QR codes with ZXing (Kotlin)                                     |
| `plugins/`               | Changes to the generated Android project                                                    |

## Rules to keep

- **Nothing is logged.** The linter refuses `console` in the app. In Kotlin, never log a request, a token, a body or a scanned code.
- **Tokens** are kept in SecureStore only. Never put them in a query, a log or an error.
- **Only `src/api/session.ts` sends a refresh token.** A token used twice signs the phone out on the server, with one exception: with no answer, it may be sent again within a minute, while nothing the lost answer gave was used. So the session marks the token as sent, with the time, in storage, before it goes. It sends it again for 45 seconds at most, by the phone's running time and not after a restart, and ends each request before the next. It stores new tokens before it uses them.
- **Every request goes through `src/api/http.ts`,** which limits its time and refuses redirects. Below it, `modules/http-client` never sends a body again by itself and keeps no cache. Do not make an OkHttp client of your own.
- **A page that shows an account's data** is wrapped in `perAccount`, so that it starts anew when the app switches accounts.
- **To confirm something,** use `useAsk`, not React Native's `Alert` or `Modal`. Those are windows of their own, which Android keeps above the app lock.
- **Work that opens Android's own screens,** such as a permission dialog, runs inside `whilePaused` from `useLock`.
- **Measure time away with `elapsed` from `modules/clock`,** not `Date.now()`, which the user can set back.
- **Nothing reports to third parties.** `make mobile-build` fails if the app would ship ML Kit, Play services or Firebase.
- **Offline, actions are off.** Nothing is queued to be sent later.

## A release

A version tag builds the app in `.github/workflows/release.yml`, in two jobs:

1. **Android app, unsigned** runs `make mobile-release` with no secret. The APK it leaves has no signature, so nothing installs it.
2. **Android app, signed** runs `scripts/sign-apk.sh`, once the GitHub release is there, and attaches `polythought-<version>.apk` and its `.sha256`. If it fails, the release stays as it is. Fix the cause and run that job again by itself, within 30 days.

The script aligns the APK, signs it (v2 and v3) and refuses to give one that has another certificate, the debug key, another version, no JavaScript, or can be debugged. `scripts/check-apk.sh` has those checks. The Mobile job in CI does all of this on every pull request, with a key it makes and throws away.

The key is in two secrets of the repository:

| Secret                      | What it holds                                                        |
| --------------------------- | -------------------------------------------------------------------- |
| `ANDROID_KEYSTORE_BASE64`   | The PKCS12 keystore in base64, its key under the alias `polythought` |
| `ANDROID_KEYSTORE_PASSWORD` | The password of the keystore and of its key, the same                |

The key is made once, with the password in `password.txt`:

```sh
openssl req -x509 -newkey rsa:4096 -sha256 -days 10000 -nodes -subj "/CN=Polythought" -keyout key.pem -out cert.pem
openssl pkcs12 -export -name polythought -inkey key.pem -in cert.pem -out polythought-release.p12 -passout file:password.txt
```

Keep the keystore and its password somewhere safe besides GitHub, which never shows a secret again. Android takes an update only with the same key: without it, everyone has to uninstall the app and sign in anew.

To sign one on your own machine, set `ANDROID_KEYSTORE_FILE` to the keystore and `ANDROID_KEYSTORE_PASSWORD`:

```sh
POLYTHOUGHT_APP_VERSION=v1.2.3 make mobile-release
mobile/scripts/sign-apk.sh mobile/android/app/build/outputs/apk/polythought-unsigned.apk 1.2.3 signed
```

## The version

The app has its server's version. The release workflow sets `POLYTHOUGHT_APP_VERSION` to its tag, such as `v1.2.3`; any other build is `0.0.0-dev`. Android's version code comes from it. A pre-release is `alpha`, `beta` or `rc` with a number below 33, such as `1.2.3-beta.4`; the build stops for any other.

When the server's version is newer than the app's, the app says so and links to that version's page on GitHub. It knows it from the server alone.

An app and a server work together when their API levels match: `appCompatibility` in `src/api/version.ts`, and `AppCompatibility` in `internal/adapters/httpapi/version.go`.

## The icons

`assets/` is drawn from the web app's logo. After `web/public/favicon.svg` changes, run `pnpm icons` and commit the result.
