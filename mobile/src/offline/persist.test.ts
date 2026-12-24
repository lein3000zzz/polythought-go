import type { PersistedClient } from '@tanstack/query-persist-client-core'

import { mockFiles } from '@/test/mocks'

import { dropCache, filePersister } from './persist'

const cache = (value: string) =>
  ({
    timestamp: 1,
    buster: 'dev',
    clientState: { mutations: [], queries: [value] },
  }) as unknown as PersistedClient

beforeEach(() => jest.useFakeTimers())
afterEach(() => jest.useRealTimers())

const write = () => jest.advanceTimersByTimeAsync(1000)

describe('filePersister', () => {
  it('keeps each account’s cache in a file of its own, written once a second at most', async () => {
    const a = filePersister('keep-a')
    const b = filePersister('keep-b')
    void a.persistClient(cache('first'))
    void a.persistClient(cache('last'))
    void b.persistClient(cache('other'))
    expect(mockFiles.size).toBe(0)

    await write()

    expect([...mockFiles.keys()]).toEqual([
      'document/query-cache/keep-a.json',
      'document/query-cache/keep-b.json',
    ])
    // As the app starts again.
    await expect(filePersister('keep-a').restoreClient()).resolves.toEqual(cache('last'))
    await expect(filePersister('keep-b').restoreClient()).resolves.toEqual(cache('other'))
  })

  it('has nothing to show from a file that is missing or broken', async () => {
    await expect(filePersister('none').restoreClient()).resolves.toBeUndefined()
    mockFiles.set('document/query-cache/broken.json', '{"timestamp":')
    await expect(filePersister('broken').restoreClient()).resolves.toBeUndefined()
  })

  it('removes a cache too old to show, with what was still to be written', async () => {
    const p = filePersister('old')
    void p.persistClient(cache('kept'))
    await write()
    void p.persistClient(cache('due'))
    void p.removeClient()
    await write()
    expect(mockFiles.size).toBe(0)
  })
})

describe('dropCache', () => {
  it('forgets an account for good, also what was still to be written', async () => {
    const p = filePersister('gone')
    const other = filePersister('stays')
    void p.persistClient(cache('kept'))
    void other.persistClient(cache('other'))
    await write()
    void p.persistClient(cache('due'))

    await dropCache('gone')
    await write()
    void p.persistClient(cache('late'))
    await write()

    expect([...mockFiles.keys()]).toEqual(['document/query-cache/stays.json'])
    await expect(p.restoreClient()).resolves.toBeUndefined()
    // With no file there, it is no error.
    await dropCache('gone')
  })
})
