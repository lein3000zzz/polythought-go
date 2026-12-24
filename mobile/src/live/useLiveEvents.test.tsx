import { onlineManager, QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, renderHook, waitFor } from '@testing-library/react-native'
import type { ReactNode } from 'react'
import { AppState, type AppStateStatus } from 'react-native'

import { keys } from '@/api/keys'
import { Session } from '@/api/session'
import { freshTokens } from '@/test/render'

import { useLiveEvents } from './useLiveEvents'

const encoder = new TextEncoder()

/** A server's event stream, each opening kept to write to and to see ended. */
function streams() {
  const open: { send(text: string): void; ended(): boolean }[] = []
  const session = new Session({
    server: 'https://polythought.example.com',
    loadTokens: async () => freshTokens(),
    saveTokens: async () => undefined,
    onSignedOut: () => undefined,
    fetch: async (_, init) => {
      let body!: ReadableStreamDefaultController<Uint8Array>
      const response = new Response(new ReadableStream({ start: (c) => void (body = c) }))
      open.push({
        send: (text) => body.enqueue(encoder.encode(text)),
        ended: () => init.signal?.aborted === true,
      })
      return response
    },
  })
  return { open, session }
}

let listeners: ((s: AppStateStatus) => void)[] = []
const realState = AppState.currentState

async function appIs(state: AppStateStatus) {
  await act(async () => {
    AppState.currentState = state
    for (const l of [...listeners]) l(state)
  })
}

beforeEach(() => {
  listeners = []
  AppState.currentState = 'active'
  jest.spyOn(AppState, 'addEventListener').mockImplementation((_, l) => {
    listeners.push(l as (s: AppStateStatus) => void)
    return {
      remove: () => {
        listeners = listeners.filter((x) => x !== l)
      },
    } as ReturnType<typeof AppState.addEventListener>
  })
})
afterEach(() => {
  jest.restoreAllMocks()
  AppState.currentState = realState
  onlineManager.setOnline(true)
})

async function start(session: Session) {
  const client = new QueryClient()
  const invalidate = jest.spyOn(client, 'invalidateQueries')
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  )
  const view = await renderHook(() => useLiveEvents(session), { wrapper })
  const fetched = () => invalidate.mock.calls.map(([f]) => f?.queryKey)
  return { ...view, fetched, invalidate }
}

describe('useLiveEvents', () => {
  it('fetches everything as it first opens, for what failed before it', async () => {
    const { session } = streams()
    const { fetched } = await start(session)

    await waitFor(() =>
      expect(fetched()).toEqual([
        keys.me,
        keys.stats,
        keys.confirmations,
        keys.workflows,
        keys.version,
      ]),
    )
  })

  it('fetches again what an event changed', async () => {
    const { open, session } = streams()
    const { fetched, invalidate } = await start(session)
    await waitFor(() => expect(fetched()).not.toEqual([]))
    invalidate.mockClear()

    await act(async () => open[0]!.send('event: kill_switch\ndata: {}\n\n'))
    await waitFor(() => expect(fetched()).toEqual([keys.me]))
  })

  it('closes in the background, and opens and fetches again in front', async () => {
    const { open, session } = streams()
    const { fetched, invalidate } = await start(session)
    await waitFor(() => expect(fetched()).not.toEqual([]))

    await appIs('background')
    expect(open[0]!.ended()).toBe(true)
    invalidate.mockClear()
    await new Promise((r) => setTimeout(r, 20))
    expect(open).toHaveLength(1)
    expect(fetched()).toEqual([])

    await appIs('active')
    await waitFor(() => expect(fetched()).toContainEqual(keys.me))
    expect(open).toHaveLength(2)
  })

  it('closes offline, and with the page', async () => {
    const { open, session } = streams()
    const { unmount } = await start(session)
    await waitFor(() => expect(open).toHaveLength(1))

    await act(async () => onlineManager.setOnline(false))
    expect(open[0]!.ended()).toBe(true)
    await act(async () => onlineManager.setOnline(true))
    await waitFor(() => expect(open).toHaveLength(2))

    await unmount()
    expect(open[1]!.ended()).toBe(true)
  })
})
