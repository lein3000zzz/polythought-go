import type { PersistedClient, Persister } from '@tanstack/query-persist-client-core'
import { Directory, File, Paths } from 'expo-file-system'

/** How long kept data is shown offline: older data is dropped, not shown. */
export const keepFor = 7 * 24 * 60 * 60 * 1000

/** How often at most the cache is written, as it changes with each answer. */
const throttle = 1000

// Accounts whose data was forgotten: a write still due for one is dropped. An account's
// ID is made anew at each sign-in, so none comes back.
const forgotten = new Set<string>()

function cacheDir(): Directory {
  return new Directory(Paths.document, 'query-cache')
}

function cacheFile(accountId: string): File {
  return new File(cacheDir(), `${accountId}.json`)
}

/**
 * Keeps an account's query cache in a file of its own, in the app's private storage, so
 * its last data shows offline. Android does not back it up (app.config.ts).
 */
export function filePersister(accountId: string): Persister {
  let pending: PersistedClient | undefined
  let timer: ReturnType<typeof setTimeout> | undefined

  const write = () => {
    timer = undefined
    const client = pending
    pending = undefined
    if (!client || forgotten.has(accountId)) return

    try {
      const dir = cacheDir()
      if (!dir.exists) dir.create({ intermediates: true })
      cacheFile(accountId).write(JSON.stringify(client))
    } catch {
      // A cache not written is fetched again next time.
    }
  }

  return {
    persistClient(client) {
      pending = client
      timer ??= setTimeout(write, throttle)
    },

    async restoreClient() {
      const file = cacheFile(accountId)
      if (forgotten.has(accountId) || !file.exists) return undefined

      try {
        return JSON.parse(await file.text()) as PersistedClient
      } catch {
        return undefined
      }
    },

    // Kept data too old, or from another version of the app.
    removeClient() {
      pending = undefined
      const file = cacheFile(accountId)
      if (file.exists) file.delete()
    },
  }
}

/** Forgets what was kept of an account, for good. */
export async function dropCache(accountId: string): Promise<void> {
  forgotten.add(accountId)

  const file = cacheFile(accountId)
  if (file.exists) file.delete()
}
