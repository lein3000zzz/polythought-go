---
title: Mobile app
description: Install the Android app, connect it to your server, and watch your workflows from your phone.
---

The Android app shows how your workflows do, and stops them when you need to. You build and
edit workflows in a browser, as before.

It needs a 64-bit phone with Android 10 or newer, and a server at version 0.0.7 or newer. The
phone needs a screen lock: the app makes a key for each account that only your fingerprint,
face or screen lock unlocks.

## Installing it

1. On your phone, open the
   [releases on GitHub](https://github.com/lein3000zzz/polythought-go/releases) and pick the
   newest. If your server runs an older version, pick that one.
2. Download `polythought-<version>.apk` and open it.
3. Android asks once whether your browser may install apps. Allow it, then press **Install**.

The app is not on Google Play. It reports to nobody: it talks to your server only.

### Checking it

Each release has a `.sha256` file beside the APK. With both in one folder on a computer:

```sh
sha256sum -c polythought-<version>.apk.sha256
```

On a Mac, use `shasum -a 256 -c` instead. This tells you the download is whole.

To see who signed it, use `apksigner` from the Android SDK:

```sh
apksigner verify --print-certs polythought-<version>.apk
```

The SHA-256 of the certificate is in the release's notes, and stays the same from one release
to the next. After the first install, Android checks this itself: it refuses an update signed by
anyone else.

## Connecting your account

### With the QR code

1. In a browser, open **Settings → Devices** and press **Connect a phone**.
2. In the app, press **Scan the QR code** and point the camera at it.
3. Check the server's name, then press **Sign in**.

The code works once, for ten minutes. Without a camera, type the server's address in the app,
choose **Pairing code** and type the code shown under the QR code.

### With your password

Type the server's address, then your email and password.

The app takes plain `http` only for an address on your own network, such as
`http://192.168.1.20:3000`, and warns you. Any other server needs `https`.

You can add several accounts, on one server or on many. Switch between them with the round button
at the top.

## What it does

- **Home** shows what your workflows made today and since the start, on paper and live, your kill
  switch, and how many actions wait for you and how many runs failed.
- **Workflows** lists them with their mode and last run. Open one to see its profit, recent runs
  and recent orders.
- **Switch a workflow off** in the list or on its page. If it has live orders resting, you choose
  whether they are cancelled too.
- **Turn the [kill switch](/docs/guides/copy-traders/#stopping-it) on** on Home. It stops all live
  trading, and the server cancels the live orders that rest.

Without a connection the app shows what it had, with the time it is from. You cannot switch
anything until it is back online, and nothing is kept to be sent later.

## What it cannot do yet

- Switch a workflow on, run one, or turn the kill switch off.
- Show held actions, or approve and refuse them.
- Send you alerts. Until then, use [Telegram](/docs/guides/telegram/) or email.

Do these in a browser for now.

## The app lock

The app locks when it starts, and after 5 minutes in the background. Your fingerprint, face or
screen lock opens it. Choose another time, from at once to 30 minutes, under **Settings → App
lock**.

The app is hidden in the list of recent apps, and Android takes no screenshots of it.

## Signing out

Press **Sign out** under **Settings** in the app. The server ends the phone's access, and the
phone forgets the account, its key and its data.

If you lost the phone, open **Settings → Devices** in a browser and press **Revoke** beside it. It
loses its access at once. Sign out in the app before you uninstall it, or the phone stays in that
list until you revoke it.

## Updating it

When your server runs a newer version than the app, the app says so on Home and under
**Settings**, with a link to the download. Install the newer APK over the one you have: your
accounts stay. The app does not ask GitHub anything by itself.

[Obtainium](https://obtainium.imranr.dev) can do this for you. Add
`https://github.com/lein3000zzz/polythought-go` as an app there, and it follows the releases and
offers each new APK. Update your server too: an app much newer than its server may say that they do
not work together.

If you tried a build named `polythought-debug-key.apk` before, sign out in it and uninstall it
first. It has another signature, so Android does not install a release over it.
