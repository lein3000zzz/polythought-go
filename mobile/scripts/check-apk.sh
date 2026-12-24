#!/usr/bin/env bash
# Checks an APK before anyone gets it. It fails, saying why, unless the APK runs by itself,
# cannot be debugged, says the version it should, and is signed by who it should be.
#
#   check-apk.sh <apk> <version> <signer>
#
# version: as Android shows it, such as 1.2.3, or 0.0.0-dev-debug-key
# signer:  none, for one not signed yet
#          debug, for the debug key, which anyone has
#          or the SHA-256 of the certificate it must be signed with, in hex
#
# Needs ANDROID_HOME, and Java for apksigner.
set -euo pipefail

if [ $# -ne 3 ]; then
  sed -n '2,/^$/s/^# \{0,1\}//p' "$0" >&2
  exit 2
fi
apk=$1 version=$2 signer=$3

fail() {
  echo "$apk $1" >&2
  exit 1
}

[ -f "$apk" ] || fail "is not there"
tools=$(find "${ANDROID_HOME:?is not set to the directory of the Android SDK}/build-tools" \
  -mindepth 1 -maxdepth 1 -type d | sort -V | tail -1)

files=$(unzip -l "$apk")
grep -q ' assets/index\.android\.bundle$' <<<"$files" ||
  fail "has no JavaScript in it: it would run only next to Metro"

badging=$("$tools/aapt2" dump badging "$apk")
if grep -q '^application-debuggable' <<<"$badging"; then
  fail "can be debugged: anyone with a cable could read its requests"
fi
grep -q "^package: name='dev\.lein3000\.polythought' " <<<"$badging" || fail "is not Polythought"
grep -qF " versionName='$version' " <<<"$badging" ||
  fail "does not say it is version $version: $(grep -o "versionName='[^']*'" <<<"$badging")"

# What the app itself shows at Settings, About.
config=$(unzip -p "$apk" assets/app.config)
grep -qF "\"version\":\"${version%-debug-key}\"" <<<"$config" ||
  fail "does not show version ${version%-debug-key} in the app"
case $version in
  *-debug-key) grep -qF '"signedWith":"debug key"' <<<"$config" || fail "does not show in the app that it has the debug key" ;;
  *) ! grep -qF '"signedWith"' <<<"$config" || fail "shows in the app that it is not a release" ;;
esac

if [ "$signer" = none ]; then
  if "$tools/apksigner" verify "$apk" >/dev/null 2>&1; then fail "is signed already"; fi
  exit 0
fi

# From Android 7, before v3 signatures: else apksigner looks at v3 alone, which is enough for
# the versions the app runs on.
signature=$("$tools/apksigner" verify --verbose --print-certs --min-sdk-version 24 "$apk") ||
  fail "has no valid signature"

if [ "$signer" = debug ]; then
  grep -q 'CN=Android Debug' <<<"$signature" || fail "is not signed with the debug key"
  exit 0
fi

if grep -q 'CN=Android Debug' <<<"$signature"; then fail "is signed with the debug key"; fi
certificates=$(grep -oiE 'certificate SHA-256 digest: [0-9a-f]{64}' <<<"$signature" |
  sed 's/.*: //' | tr 'A-F' 'a-f' | sort -u)
[ "$certificates" = "$signer" ] || fail "is signed by $certificates, not by $signer"
for scheme in v2 v3; do
  grep -qE "^Verified using $scheme scheme .*: true$" <<<"$signature" || fail "has no $scheme signature"
done
