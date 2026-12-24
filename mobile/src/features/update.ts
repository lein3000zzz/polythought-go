// The versions a release may have, as app.config.ts orders them for Android.
const form = /^(\d+)\.(\d+)\.(\d+)(?:-(alpha|beta|rc)(?:\.(\d+))?)?$/
const kinds = ['alpha', 'beta', 'rc', undefined]

function parts(version: string): number[] | undefined {
  const m = form.exec(version)
  return m
    ? [Number(m[1]), Number(m[2]), Number(m[3]), kinds.indexOf(m[4]), Number(m[5] ?? 0)]
    : undefined
}

/**
 * The version to update the app to: the server's, when it is newer. None for a development
 * build of either, which says nothing of what is newer.
 */
export function updateTo(server: string, app: string): string | undefined {
  const to = parts(server)
  const from = parts(app)
  if (!to || !from) return undefined

  const i = to.findIndex((n, k) => n !== from[k])
  return i >= 0 && to[i]! > from[i]! ? server : undefined
}

/** Where a version is downloaded: opened in the browser, never asked by the app itself. */
export function releasePage(version: string): string {
  return `https://github.com/lein3000zzz/polythought-go/releases/tag/v${version}`
}
