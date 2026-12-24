// How a release build is signed. Expo's template signs it with the debug key, which anyone has,
// and nothing else about the APK tells: so its version says it. The APK of a release is left
// unsigned, for scripts/sign-apk.sh, so it never has that key.
const { withAppBuildGradle } = require('expo/config-plugins')

const block = /(\n    buildTypes \{[\s\S]*?\n        release \{\n)([\s\S]*?)(\n        \})/
const debugKey = /^( *)signingConfig signingConfigs\.debug$/m
const suffix = "            versionNameSuffix '-debug-key'\n"

/** Changes the release build type of an app/build.gradle. */
function setSigning(gradle, { release }) {
  const found = block.exec(gradle)
  if (!found || !debugKey.test(found[2])) {
    throw new Error('app/build.gradle has no release build type signed with the debug key')
  }

  const [, before, inside, after] = found
  const changed = release
    ? inside.replace(debugKey, '$1signingConfig null')
    : (inside.includes(suffix.trim()) ? '' : suffix) + inside

  return gradle.replace(block, () => before + changed + after)
}

/** @type {import('expo/config-plugins').ConfigPlugin<{ release: boolean }>} */
module.exports = function withSigning(config, props) {
  return withAppBuildGradle(config, (c) => {
    c.modResults.contents = setSigning(c.modResults.contents, props)
    return c
  })
}
module.exports.setSigning = setSigning
