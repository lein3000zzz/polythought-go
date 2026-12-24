// Keeps the app's data out of a move to a new phone: from Android 12, allowBackup alone
// stops cloud backups only. The new phone signs in anew, with a key of its own.
const { mkdir, writeFile } = require('node:fs/promises')
const { join } = require('node:path')

const { AndroidConfig, withAndroidManifest, withDangerousMod } = require('expo/config-plugins')

// Every place Android copies an app's data from.
const domains = [
  'root',
  'file',
  'database',
  'sharedpref',
  'external',
  'device_root',
  'device_file',
  'device_database',
  'device_sharedpref',
]

const none = domains.map((d) => `    <exclude domain="${d}" path="." />`).join('\n')

const rules = `<?xml version="1.0" encoding="utf-8"?>
<data-extraction-rules>
  <cloud-backup>
${none}
  </cloud-backup>
  <device-transfer>
${none}
  </device-transfer>
</data-extraction-rules>
`

/** @type {import('expo/config-plugins').ConfigPlugin} */
module.exports = function withNoDataTransfer(config) {
  config = withAndroidManifest(config, (c) => {
    const app = AndroidConfig.Manifest.getMainApplicationOrThrow(c.modResults)
    app.$['android:dataExtractionRules'] = '@xml/data_extraction_rules'
    return c
  })

  return withDangerousMod(config, [
    'android',
    async (c) => {
      const dir = join(c.modRequest.platformProjectRoot, 'app/src/main/res/xml')
      await mkdir(dir, { recursive: true })
      await writeFile(join(dir, 'data_extraction_rules.xml'), rules)
      return c
    },
  ])
}
