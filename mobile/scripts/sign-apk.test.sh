#!/usr/bin/env bash
# Tries sign-apk.sh on the APK of a release with a key made for it and thrown away, made as
# the owner's is (README.md).
#
#   sign-apk.test.sh <unsigned apk> <version>
set -euo pipefail

unsigned=$1 version=$2
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/polythought.XXXXXX")
trap 'rm -rf "${work:?}"' EXIT
# Where the script makes its own files: nothing of them may stay.
mkdir "$work/tmp"
export TMPDIR=$work/tmp

key() { # directory, name on the certificate
  mkdir "$work/$1"
  openssl rand -hex 24 >"$work/$1/password.txt"
  openssl req -x509 -newkey rsa:4096 -sha256 -days 10000 -nodes -subj "/CN=$2" \
    -keyout "$work/$1/key.pem" -out "$work/$1/cert.pem" 2>/dev/null
  openssl pkcs12 -export -name polythought -inkey "$work/$1/key.pem" -in "$work/$1/cert.pem" \
    -out "$work/$1/polythought-release.p12" -passout "file:$work/$1/password.txt"
}

sign() { # key's directory, version, where to
  ANDROID_KEYSTORE_BASE64=$(base64 <"$work/$1/polythought-release.p12") \
    ANDROID_KEYSTORE_PASSWORD=$(cat "$work/${4:-$1}/password.txt") \
    "$here/sign-apk.sh" "$unsigned" "$2" "$work/$3" >"$work/$3.log" 2>&1
}

refused() { # what is tried, words it must say, where to
  if [ -e "$work/$3" ]; then echo "$1: it left an APK"; exit 1; fi
  grep -qF "$2" "$work/$3.log" || { echo "$1: it does not say \"$2\":"; cat "$work/$3.log"; exit 1; }
  echo "refused, as it should be: $1"
}

key owner Polythought
key debug 'Android Debug'

sign owner "$version" good || { cat "$work/good.log"; exit 1; }
cat "$work/good.log"
(cd "$work/good" && if command -v sha256sum >/dev/null; then sha256sum -c ./*.sha256; else shasum -a 256 -c ./*.sha256; fi)

sign owner 9.9.9 version && exit 1
refused 'another version' 'does not say it is version 9.9.9' version

sign debug "$version" debugkey && exit 1
refused 'a key named as the debug key' 'is signed with the debug key' debugkey

sign owner "$version" password debug && exit 1
refused 'a wrong password' 'ANDROID_KEYSTORE_PASSWORD is not its password' password

env -u ANDROID_KEYSTORE_BASE64 -u ANDROID_KEYSTORE_FILE -u ANDROID_KEYSTORE_PASSWORD \
  "$here/sign-apk.sh" "$unsigned" "$version" "$work/nokey" >"$work/nokey.log" 2>&1 && exit 1
refused 'no secrets' 'Set ANDROID_KEYSTORE_BASE64 ANDROID_KEYSTORE_PASSWORD' nokey

unsigned=$work/good/polythought-$version.apk
sign owner "$version" twice && exit 1
refused 'an APK signed already' 'is signed already' twice

for secret in "$work"/*/password.txt; do
  if grep -rqF "$(cat "$secret")" "$work"/*.log; then echo "a password is in the log"; exit 1; fi
done
if [ -n "$(ls -A "$TMPDIR")" ]; then echo "it left files behind: $(ls -A "$TMPDIR")"; exit 1; fi
echo "sign-apk.sh does what it should"
