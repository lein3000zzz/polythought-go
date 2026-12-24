import { apiError, fakeServer, json } from '@/test/server'

import { NetworkError } from './errors'
import {
  appCompatibility,
  checkServer,
  compatibilityProblem,
  IncompatibleServerError,
} from './version'

describe('compatibilityProblem', () => {
  it('takes a server at the app’s level', () => {
    expect(appCompatibility).toBe(1)
    expect(compatibilityProblem({ version: '0.1.0', compatibility: 1 })).toBeUndefined()
  })

  it('asks for the server to be updated when it is older', () => {
    expect(compatibilityProblem({ version: '0.1.0', compatibility: 1 }, 2)).toBe(
      'This server runs version 0.1.0, which is older than this app works with. Ask its admin to update it.',
    )
  })

  it('asks for the app to be updated when the server is newer', () => {
    expect(compatibilityProblem({ version: 'dev', compatibility: 2 })).toBe(
      'This server runs a development build, which is newer than this app works with. Update the app.',
    )
  })
})

describe('checkServer', () => {
  it('gives the version of a server the app works with', async () => {
    const server = fakeServer()
    server.on('GET /version', () => json({ version: '0.2.0', compatibility: 1 }))

    await expect(checkServer(server.origin, server.fetch)).resolves.toEqual({
      version: '0.2.0',
      compatibility: 1,
    })
    // It asks with no sign-in.
    expect(server.log).toEqual([{ method: 'GET', path: '/version', token: undefined }])
  })

  it('refuses a server at another level, saying what to update', async () => {
    const server = fakeServer()
    server.on('GET /version', () => json({ version: '0.9.0', compatibility: 2 }))

    const e = await checkServer(server.origin, server.fetch).catch((x: unknown) => x)
    expect(e).toBeInstanceOf(IncompatibleServerError)
    expect((e as Error).message).toMatch(/newer than this app works with\. Update the app\./)
  })

  it('refuses a server from before the app', async () => {
    const server = fakeServer()
    server.on('GET /version', () => apiError(404, 'not_found'))

    await expect(checkServer(server.origin, server.fetch)).rejects.toThrow(
      /older than this app works with/,
    )
  })

  it('refuses what is not a Polythought server', async () => {
    const server = fakeServer()
    server.on('GET /version', () => new Response('<html></html>', { status: 200 }))

    await expect(checkServer(server.origin, server.fetch)).rejects.toThrow(
      /No Polythought server answered/,
    )

    server.on('GET /version', () => json({ version: 1, compatibility: '1' }))
    await expect(checkServer(server.origin, server.fetch)).rejects.toThrow(
      /No Polythought server answered/,
    )
  })

  it('says when the server could not be reached', async () => {
    const server = fakeServer()

    await expect(checkServer('https://elsewhere.example.com', server.fetch)).rejects.toBeInstanceOf(
      NetworkError,
    )
  })
})
