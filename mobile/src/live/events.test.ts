import { Session } from '@/api/session'
import { backoff } from '@/lib/sleep'
import { apiError, fakeServer } from '@/test/server'

import { EventStreamParser, invalidations } from './events'
import { followEvents, silence } from './stream'

describe('EventStreamParser', () => {
  it('reads events cut anywhere, skipping comments', () => {
    const p = new EventStreamParser()
    const out = [
      ...p.push(': keep-alive\n\nevent: work'),
      ...p.push('flow\ndata: {"workflowId":"w1",'),
      ...p.push('"switch":"off"}\n'),
      ...p.push('\nevent: kill_switch\r\ndata: {"on":true}\r'),
      ...p.push('\n\r\n'),
    ]

    expect(out).toEqual([
      { event: 'workflow', data: '{"workflowId":"w1","switch":"off"}' },
      { event: 'kill_switch', data: '{"on":true}' },
    ])
  })

  it('joins a data field over lines, and names an unnamed event message', () => {
    const p = new EventStreamParser()
    expect(p.push('data: a\ndata: b\n\n')).toEqual([{ event: 'message', data: 'a\nb' }])
  })
})

describe('invalidations', () => {
  it('fetches again what each event changes', () => {
    const wf = JSON.stringify({ workflowId: 'w1' })
    expect(invalidations({ event: 'execution', data: wf })).toEqual([
      ['stats'],
      ['workflow', 'w1', 'executions'],
    ])
    expect(invalidations({ event: 'order', data: wf })).toEqual([
      ['stats'],
      ['workflow', 'w1', 'orders'],
      ['workflow', 'w1', 'trading'],
    ])
    expect(invalidations({ event: 'workflow', data: wf })).toEqual([['stats'], ['workflow', 'w1']])
    expect(invalidations({ event: 'confirmation', data: '{}' })).toEqual([['confirmations']])
    expect(invalidations({ event: 'kill_switch', data: '{}' })).toEqual([['me']])
    expect(invalidations({ event: 'unknown', data: '{}' })).toEqual([])
  })

  it('fetches every workflow again when an event does not say which', () => {
    expect(invalidations({ event: 'order', data: 'not json' })).toEqual([['stats'], ['workflow']])
  })
})

describe('backoff', () => {
  it('doubles from a second up to a minute', () => {
    expect([1, 2, 3, 4, 6, 7, 20].map(backoff)).toEqual([
      1000, 2000, 4000, 8000, 32_000, 60_000, 60_000,
    ])
  })
})

function streamOf(chunks: string[]): Response {
  const encoder = new TextEncoder()
  return new Response(
    new ReadableStream({
      start(controller) {
        for (const c of chunks) controller.enqueue(encoder.encode(c))
        controller.close()
      },
    }),
    { status: 200, headers: { 'Content-Type': 'text/event-stream' } },
  )
}

describe('followEvents', () => {
  const tokens = { accessToken: 'pd_0', refreshToken: 'pdr_0', expiresAt: Date.now() + 3_600_000 }

  it('opens the stream again after it drops, waiting longer each time it fails', async () => {
    const server = fakeServer()
    let opens = 0
    server.on('GET /events', () => {
      opens++
      if (opens === 1) return streamOf(['event: kill_switch\ndata: {"on":true}\n\n'])
      if (opens === 2) return apiError(503, 'upstream_unavailable')
      return streamOf([])
    })
    const session = new Session({
      server: server.origin,
      loadTokens: async () => tokens,
      saveTokens: async () => undefined,
      onSignedOut: () => undefined,
      fetch: server.fetch,
    })

    const abort = new AbortController()
    const waits: number[] = []
    const events: string[] = []
    let opened = 0

    await followEvents(session, {
      signal: abort.signal,
      onOpen: () => opened++,
      onEvent: (e) => events.push(e.event),
      sleep: async (ms) => {
        waits.push(ms)
        if (waits.length === 3) abort.abort()
      },
    })

    expect(events).toEqual(['kill_switch'])
    expect(opened).toBe(2)
    // Dropped after it opened: 1 s. Refused: 2 s. Opened again, then dropped: 1 s.
    expect(waits).toEqual([1000, 2000, 1000])
    expect(server.log.every((l) => l.token === 'pd_0')).toBe(true)
  })

  it('stops for good once the account is signed out', async () => {
    const server = fakeServer()
    server.on('GET /events', () => apiError(401, 'unauthenticated'))
    server.on('POST /devices/refresh', () => apiError(401, 'unauthenticated'))
    const signedOut: string[] = []
    const session = new Session({
      server: server.origin,
      loadTokens: async () => tokens,
      saveTokens: async () => undefined,
      onSignedOut: (r) => signedOut.push(r),
      fetch: server.fetch,
    })

    const sleep = jest.fn(async () => undefined)
    await followEvents(session, {
      signal: new AbortController().signal,
      onOpen: () => undefined,
      onEvent: () => undefined,
      sleep,
    })

    expect(signedOut).toEqual(['ended'])
    expect(sleep).not.toHaveBeenCalled()
  })

  it('opens again when the server went silent, and not while it pings', async () => {
    jest.useFakeTimers()
    try {
      const encoder = new TextEncoder()
      const bodies: ReadableStreamDefaultController<Uint8Array>[] = []
      const signals: (AbortSignal | null | undefined)[] = []
      const session = new Session({
        server: 'https://polythought.example.com',
        loadTokens: async () => ({ ...tokens, expiresAt: Date.now() + 86_400_000 }),
        saveTokens: async () => undefined,
        onSignedOut: () => undefined,
        fetch: async (_, init) => {
          signals.push(init.signal)
          return new Response(new ReadableStream({ start: (c) => void bodies.push(c) }))
        },
      })
      const abort = new AbortController()
      const done = followEvents(session, {
        signal: abort.signal,
        onOpen: () => undefined,
        onEvent: () => undefined,
      })

      for (let i = 0; i < 20; i++) {
        await jest.advanceTimersByTimeAsync(15_000)
        bodies[0]!.enqueue(encoder.encode(': ping\n\n'))
      }
      expect(bodies).toHaveLength(1)

      await jest.advanceTimersByTimeAsync(silence + 1000)
      expect(signals[0]?.aborted).toBe(true)
      expect(bodies).toHaveLength(2)

      // Asked to stop, it does at once, with nothing left to go off later.
      abort.abort()
      await done
      expect(jest.getTimerCount()).toBe(0)
      expect(bodies).toHaveLength(2)
    } finally {
      jest.useRealTimers()
    }
  })
})
