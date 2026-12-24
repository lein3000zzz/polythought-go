const { mkdtemp, readFile, rm } = require('node:fs/promises')
const { tmpdir } = require('node:os')
const { join } = require('node:path')

const { default: appConfig } = require('../app.config')

const withNoDataTransfer = require('./noDataTransfer')

it('lets nothing of the app move to another phone', async () => {
  expect(appConfig.plugins).toContain('./plugins/noDataTransfer.js')
  expect(appConfig.android.allowBackup).toBe(false)

  const { mods } = withNoDataTransfer({ name: 'x', slug: 'x' })
  const root = await mkdtemp(join(tmpdir(), 'rules-'))
  try {
    const modRequest = { platformProjectRoot: root, nextMod: (c) => c }
    const app = { $: { 'android:name': '.MainApplication' } }
    await mods.android.manifest({ modRequest, modResults: { manifest: { application: [app] } } })
    expect(app.$['android:dataExtractionRules']).toBe('@xml/data_extraction_rules')

    await mods.android.dangerous({ modRequest })
    const file = join(root, 'app/src/main/res/xml/data_extraction_rules.xml')
    const rules = await readFile(file, 'utf8')
    for (const part of ['cloud-backup', 'device-transfer']) {
      const inside = rules.split(`<${part}>`)[1].split(`</${part}>`)[0]
      for (const d of ['root', 'file', 'database', 'sharedpref', 'external', 'device_file']) {
        expect(inside).toContain(`<exclude domain="${d}" path="." />`)
      }
      expect(inside).not.toContain('<include')
    }
  } finally {
    await rm(root, { recursive: true })
  }
})
