const { setSigning } = require('./signing')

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
            // Caution!
            signingConfig signingConfigs.debug
            minifyEnabled true
        }
    }
}
`

/** The app's config with this environment, as Expo reads it. */
function appConfig(env) {
  const before = process.env
  process.env = { ...before, POLYTHOUGHT_APP_RELEASE: '', POLYTHOUGHT_APP_VERSION: '', ...env }
  try {
    let config
    jest.isolateModules(() => {
      config = require('../app.config').default
    })
    return config
  } finally {
    process.env = before
  }
}

const signing = (config) => config.plugins.find((p) => p[0] === './plugins/signing.js')[1]

it('says of a build that is no release that it has the debug key', () => {
  const marked = gradle.replace(
    'release {\n',
    "release {\n            versionNameSuffix '-debug-key'\n",
  )
  expect(setSigning(gradle, { release: false })).toBe(marked)
  expect(setSigning(marked, { release: false })).toBe(marked)

  for (const env of [{}, { POLYTHOUGHT_APP_VERSION: 'v1.2.3' }]) {
    const config = appConfig(env)
    expect(signing(config)).toEqual({ release: false })
    // The app's own Settings page says it too.
    expect(config.extra).toEqual({ signedWith: 'debug key' })
  }
})

it('leaves the APK of a release unsigned, and says nothing of a debug key', () => {
  const unsigned = setSigning(gradle, { release: true })
  expect(unsigned).toBe(
    gradle.replace(
      '// Caution!\n            signingConfig signingConfigs.debug',
      '// Caution!\n            signingConfig null',
    ),
  )

  const config = appConfig({
    POLYTHOUGHT_APP_RELEASE: '1',
    POLYTHOUGHT_APP_VERSION: 'v1.2.3-rc.4',
  })
  expect(signing(config)).toEqual({ release: true })
  expect(config).toMatchObject({ version: '1.2.3-rc.4', extra: {} })
  expect(config.android.versionCode).toBe(1_020_370)
})

it('stops the build when the template changed, rather than leave it as it is', () => {
  for (const release of [true, false]) {
    expect(() => setSigning('android {}', { release })).toThrow('no release build type')
  }
})
