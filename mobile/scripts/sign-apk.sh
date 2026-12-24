#!/usr/bin/env bash
# Signs the APK of a release, as `make mobile-release` leaves it, and checks the result.
#
#   sign-apk.sh <unsigned apk> <version> <directory>
#
# It writes polythought-<version>.apk and its .sha256 to the directory, and says the SHA-256
# of the certificate. It takes from the environment, so no argument list or log has them:
#
#   ANDROID_KEYSTORE_BASE64    the PKCS12 keystore in base64, its key under the alias polythought
#   ANDROID_KEYSTORE_FILE      or, on your own machine, the keystore's file
#   ANDROID_KEYSTORE_PASSWORD  the password of the keystore and of its key, the same
#
# Needs ANDROID_HOME, openssl, and Java for apksigner. README.md says how to make the key.
set +x -euo pipefail
umask 077

if [ $# -ne 3 ]; then
  sed -n '2,/^set /{/^set /d;s/^# \{0,1\}//p;}' "$0" >&2
  exit 2
fi
unsigned=$1 version=$2 out=$3
here=$(cd "$(dirname "$0")" && pwd)

missing=()
[ -n "${ANDROID_KEYSTORE_BASE64:-}${ANDROID_KEYSTORE_FILE:-}" ] || missing+=(ANDROID_KEYSTORE_BASE64)
[ -n "${ANDROID_KEYSTORE_PASSWORD:-}" ] || missing+=(ANDROID_KEYSTORE_PASSWORD)
if [ ${#missing[@]} -gt 0 ]; then
  echo "The APK is not signed. Set ${missing[*]}: on GitHub in the repository's Settings, Secrets and variables, Actions. Then run this job again." >&2
  exit 1
fi

tools=$(find "${ANDROID_HOME:?is not set to the directory of the Android SDK}/build-tools" \
  -mindepth 1 -maxdepth 1 -type d | sort -V | tail -1)

work=$(mktemp -d "${TMPDIR:-/tmp}/polythought.XXXXXX")
trap 'rm -rf "${work:?}"' EXIT

keystore=${ANDROID_KEYSTORE_FILE:-$work/release.p12}
if [ -z "${ANDROID_KEYSTORE_FILE:-}" ]; then
  # printf is the shell's own: what it writes is in no argument list.
  printf '%s' "$ANDROID_KEYSTORE_BASE64" | base64 -d >"$keystore" 2>/dev/null || {
    echo "ANDROID_KEYSTORE_BASE64 is not base64." >&2
    exit 1
  }
fi
unset ANDROID_KEYSTORE_BASE64
# A line's end that came along as the secret was pasted is not part of it.
ANDROID_KEYSTORE_PASSWORD=${ANDROID_KEYSTORE_PASSWORD%$'\n'}
export ANDROID_KEYSTORE_PASSWORD=${ANDROID_KEYSTORE_PASSWORD%$'\r'}

openssl pkcs12 -in "$keystore" -passin env:ANDROID_KEYSTORE_PASSWORD -nokeys -out "$work/cert.pem" 2>/dev/null || {
  echo "The keystore does not open: it is not PKCS12, or ANDROID_KEYSTORE_PASSWORD is not its password." >&2
  exit 1
}
fingerprint=$(openssl x509 -in "$work/cert.pem" -noout -fingerprint -sha256 | sed 's/.*=//')
digest=$(tr -d ':' <<<"$fingerprint" | tr 'A-F' 'a-f')

"$here/check-apk.sh" "$unsigned" "$version" none

# On 16 KB boundaries, which Android 15 may ask of native libraries.
"$tools/zipalign" -P 16 -f 4 "$unsigned" "$work/aligned.apk"
"$tools/apksigner" sign \
  --ks "$keystore" --ks-type PKCS12 --ks-key-alias polythought \
  --ks-pass env:ANDROID_KEYSTORE_PASSWORD \
  --v1-signing-enabled false --v2-signing-enabled true \
  --v3-signing-enabled true --v4-signing-enabled false \
  --out "$work/signed.apk" "$work/aligned.apk"
unset ANDROID_KEYSTORE_PASSWORD

"$tools/zipalign" -c -P 16 4 "$work/signed.apk"
"$here/check-apk.sh" "$work/signed.apk" "$version" "$digest"

name=polythought-$version.apk
mkdir -p "$out"
cp "$work/signed.apk" "$out/$name"
(cd "$out" && if command -v sha256sum >/dev/null; then sha256sum "$name"; else shasum -a 256 "$name"; fi) >"$work/sha256"
cp "$work/sha256" "$out/$name.sha256"
chmod 644 "$out/$name" "$out/$name.sha256"

echo "Signed $out/$name"
echo "SHA-256 of the certificate: $fingerprint"
if [ -n "${GITHUB_OUTPUT:-}" ]; then echo "certificate=$fingerprint" >>"$GITHUB_OUTPUT"; fi
