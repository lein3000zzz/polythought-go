#!/usr/bin/env bash
# Starts an emulator with this system image, and waits until it is up.
set -euo pipefail
image=$1
export PATH="$ANDROID_HOME/cmdline-tools/latest/bin:$ANDROID_HOME/platform-tools:$ANDROID_HOME/emulator:$PATH"

(yes || true) | sdkmanager --install emulator "$image" >/dev/null
echo no | avdmanager create avd --force -n proof -k "$image" --device pixel_6 >/dev/null
nohup emulator -avd proof -no-window -no-audio -no-boot-anim -no-snapshot -no-metrics \
  -gpu swiftshader_indirect -memory 4096 -cores 4 >emulator.log 2>&1 &

timeout 300 adb wait-for-device
timeout 300 bash -c 'until [ "$(adb shell getprop sys.boot_completed | tr -d "\r")" = 1 ]; do sleep 3; done'
echo "Android $(adb shell getprop ro.build.version.release), API $(adb shell getprop ro.build.version.sdk)"
adb shell dumpsys package com.google.android.gms | grep -m1 versionName || echo 'no Play services'
# Play services settle after the boot; then the network is there too.
sleep 30
adb shell 'ping -c 1 -W 5 fcm.googleapis.com >/dev/null && echo network ok || echo no ping'
