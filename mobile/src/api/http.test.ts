import { errorMessage, NetworkError, RedirectError } from './errors'
import { openStream, requestTimeout, send, type FetchLike } from './http'

const url = 'https://polythought.example.com/api/v1/devices/login'
const never = () => new Promise<never>(() => undefined)

beforeEach(() => jest.useFakeTimers())
afterEach(() => jest.useRealTimers())

describe('send', () => {
  it.each([
    ['whose answer never comes', async () => never()],
    [
      'whose answer stops halfway',
      async () => Object.assign(new Response('x'), { text: () => never() }),
    ],
  ] as [string, FetchLike][])('gives up on a request %s, and ends it', async (_, impl) => {
    let signal: AbortSignal | null | undefined
    const sending = send((u, init) => {
      signal = init.signal
      return impl(u, init)
    }, url)
    const failed = sending.catch((e: unknown) => e)

    await jest.advanceTimersByTimeAsync(requestTimeout - 1)
    expect(signal?.aborted).toBe(false)
    await jest.advanceTimersByTimeAsync(1)
    expect(await failed).toBeInstanceOf(NetworkError)
    expect(signal?.aborted).toBe(true)
  })

  it('leaves no timer behind', async () => {
    const response = await send(async () => new Response('{"a":1}', { status: 201 }), url)
    expect(response.status).toBe(201)
    await expect(response.json()).resolves.toEqual({ a: 1 })
    expect((await send(async () => new Response(null, { status: 204 }), url)).status).toBe(204)
    expect(jest.getTimerCount()).toBe(0)
  })

  it('ends with whoever asked for it', async () => {
    const abort = new AbortController()
    const sending = send(never, url, { signal: abort.signal })
    abort.abort()
    await expect(sending).rejects.toMatchObject({ name: 'AbortError' })
  })

  it.each([301, 302, 303, 307, 308])('refuses a %i, and follows it nowhere', async (status) => {
    const asked: [string, RequestInit][] = []
    const impl: FetchLike = async (u, init) => {
      asked.push([u, init])
      return new Response(null, {
        status,
        headers: { Location: 'http://elsewhere.example.com/api/v1/devices/login?token=x' },
      })
    }

    const error: unknown = await send(impl, url, { method: 'POST', body: 'password' }).catch(
      (e: unknown) => e,
    )

    expect(error).toBeInstanceOf(RedirectError)
    expect(errorMessage(error)).toContain('leads on to http://elsewhere.example.com, ')
    expect(errorMessage(error)).not.toContain('token')
    expect(asked).toHaveLength(1)
    // React Native's own fetch must not follow it either.
    expect(asked[0]![1].redirect).toBe('manual')
  })

  it.each(['/elsewhere', 'https://polythought.example.com/x', 'https://a@b.example.com/', ''])(
    'names no other address when a redirect to %j has none to trust',
    async (location) => {
      const impl = async () => new Response(null, { status: 302, headers: { Location: location } })
      await expect(send(impl, url)).rejects.toThrow(/^This server answered with a redirect/)
    },
  )
})

describe('openStream', () => {
  it('limits the wait for its start only, and ends as asked', async () => {
    let signal: AbortSignal | null | undefined
    const impl: FetchLike = async (_, init) => {
      signal = init.signal
      return new Response('x')
    }
    const outer = new AbortController()
    await openStream(impl, url, { signal: outer.signal })
    await jest.advanceTimersByTimeAsync(requestTimeout * 10)
    expect(signal?.aborted).toBe(false)
    outer.abort()
    expect(signal?.aborted).toBe(true)

    const second = await openStream(impl, url)
    second.close()
    expect(signal?.aborted).toBe(true)

    const waiting = openStream(never, url).catch((e: unknown) => e)
    await jest.advanceTimersByTimeAsync(requestTimeout)
    expect(await waiting).toBeInstanceOf(NetworkError)
  })
})
