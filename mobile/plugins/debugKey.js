// Says in the APK's version that it is signed with the debug key. Expo's template signs a
// release build with that key, which anyone has, and nothing else about the APK tells.
const { withAppBuildGradle } = require('expo/config-plugins')

const release = /(\n    buildTypes \{[\s\S]*?\n        release \{\n)/

/** Puts the suffix in the release build type of an app/build.gradle. */
function markDebugKey(gradle) {
  if (gradle.includes("versionNameSuffix '-debug-key'")) return gradle
  if (!release.test(gradle)) throw new Error('app/build.gradle has no release build type to mark')
  return gradle.replace(release, "$1            versionNameSuffix '-debug-key'\n")
}

/** @type {import('expo/config-plugins').ConfigPlugin} */
module.exports = function withDebugKeyMark(config) {
  return withAppBuildGradle(config, (c) => {
    c.modResults.contents = markDebugKey(c.modResults.contents)
    return c
  })
}
module.exports.markDebugKey = markDebugKey
