#!/usr/bin/env bash
# Starts an emulator with this system image, and waits until it is up.
set -euo pipefail
image=$1
export PATH="$ANDROID_HOME/cmdline-tools/latest/bin:$ANDROID_HOME/platform-tools:$ANDROID_HOME/emulator:$PATH"
# avdmanager and the emulator would each look in a place of their own here.
export ANDROID_AVD_HOME="$HOME/.android/avd"
mkdir -p "$ANDROID_AVD_HOME"

failed() {
  echo "the emulator did not start: $1"
  tail -60 emulator.log || true
  exit 1
}

(yes 2>/dev/null || true) | sdkmanager --install emulator "$image" >sdkmanager.log 2>&1 || { tail -20 sdkmanager.log; exit 1; }
echo no | avdmanager create avd --force -n proof -k "$image" --device pixel_6 2>&1 | tail -3
echo "devices: $(emulator -list-avds 2>/dev/null | tr '\n' ' ')"
emulator -accel-check || true

nohup emulator -avd proof -no-window -no-audio -no-boot-anim -no-snapshot \
  -gpu swiftshader_indirect -memory 4096 -cores 4 >emulator.log 2>&1 &
emulator=$!

for i in $(seq 1 120); do
  kill -0 "$emulator" 2>/dev/null || failed 'it exited'
  if [ "$(adb shell getprop sys.boot_completed 2>/dev/null | tr -d '\r')" = 1 ]; then break; fi
  [ "$i" -lt 120 ] || failed 'not up after 10 minutes'
  sleep 5
done

echo "Android $(adb shell getprop ro.build.version.release), API $(adb shell getprop ro.build.version.sdk), up after about $((i * 5)) s"
adb shell dumpsys package com.google.android.gms | grep -m1 versionName || echo 'no Play services'
# Play services settle after the boot; then the network is there too.
sleep 30
adb shell 'ping -c 1 -W 5 fcm.googleapis.com >/dev/null && echo network ok || echo no ping'
