const { default: appConfig } = require('../app.config')

const { markDebugKey } = require('./debugKey')

const gradle = `android {
    signingConfigs {
        debug {
            storeFile file('debug.keystore')
        }
    }
    buildTypes {
        debug {
            signingConfig signingConfigs.debug
        }
        release {
            signingConfig signingConfigs.debug
        }
    }
}
`

it('says in the version that a release build is signed with the debug key', () => {
  expect(appConfig.plugins).toContain('./plugins/debugKey.js')
  const marked = gradle.replace(
    'release {\n',
    "release {\n            versionNameSuffix '-debug-key'\n",
  )
  expect(markDebugKey(gradle)).toBe(marked)
  expect(markDebugKey(marked)).toBe(marked)
  // The app's own Settings page says it too.
  expect(appConfig.extra).toEqual({ signedWith: 'debug key' })
})

it('stops the build when the template changed, rather than leave it out', () => {
  expect(() => markDebugKey('android {}')).toThrow('no release build type')
})
