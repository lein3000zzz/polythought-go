#!/usr/bin/env bash
# Runs the test, then sends a message once the app's process is dead.
set -uo pipefail
export PATH="$ANDROID_HOME/platform-tools:$PATH"
app=com.example.pushproof
adb logcat -G 16M
adb install -r app/build/outputs/apk/debug/app-debug.apk
adb install -r app/build/outputs/apk/androidTest/debug/app-debug-androidTest.apk
adb shell am start -W -n $app/.MainActivity >/dev/null
adb logcat -c

adb shell am instrument -w $app.test/androidx.test.runner.AndroidJUnitRunner | tee instrument.log
echo '--- what the test says'
adb logcat -d -v raw -s PROOF | tee proof.log
grep -q '^OK (1 test)' instrument.log && grep -q '^PASSED' proof.log
passed=$?

if [ $passed = 0 ]; then
  echo '--- with the process dead'
  for f in url authorization body; do adb exec-out run-as $app cat files/dead/$f >dead.$f; done
  adb shell am start -W -n $app/.MainActivity >/dev/null
  adb shell input keyevent KEYCODE_HOME
  sleep 5
  adb shell am kill $app
  sleep 3
  echo "process before: [$(adb shell pidof $app)]"
  [ -z "$(adb shell pidof $app)" ] || passed=1
  echo "HTTP $(curl -s -o /dev/null -w '%{http_code}' -X POST "$(cat dead.url)" -H "Authorization: $(cat dead.authorization)" \
    -H 'TTL: 300' -H 'Urgency: high' -H 'Content-Encoding: aes128gcm' --data-binary @dead.body)"
  for i in $(seq 1 30); do
    if adb exec-out run-as $app cat files/received | grep -q 'account-b decrypted=true to a dead process'; then
      echo "arrived within $((i * 2)) s, process now: [$(adb shell pidof $app)]"
      dead=yes
      break
    fi
    sleep 2
  done
  [ "${dead:-}" = yes ] || { echo 'did not arrive'; passed=1; }
fi

# What went wrong, without the addresses messages go to.
adb logcat -d -v time | grep -iE 'UP-|UnifiedPush|C2m|FirebaseReceiver|MessengerIpc|GCM|pushproof|AndroidRuntime' |
  sed -E 's/[A-Za-z0-9_:-]{60,}/<long>/g' | tail -300 >logcat.log
[ $passed = 0 ] || tail -120 logcat.log
exit $passed
