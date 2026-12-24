import { ApiError, SignedOutError } from '@/api/errors'
import type { FetchLike, Session } from '@/api/session'

import { backoff, EventStreamParser, type LiveEvent } from './events'

/**
 * Reads the account's event stream until it ends, the server drops it, or `signal`
 * aborts it. The app's fetch, Expo's, gives the body as it comes.
 */
export async function readEventStream(
  session: Session,
  {
    signal,
    onOpen,
    onEvent,
    fetch: impl,
  }: {
    signal: AbortSignal
    onOpen(): void
    onEvent(e: LiveEvent): void
    fetch?: FetchLike
  },
): Promise<void> {
  const response = await session.request(
    `${session.server}/api/v1/events`,
    { headers: { Accept: 'text/event-stream' }, signal },
    impl,
  )

  if (!response.ok) {
    throw new ApiError(response.status, await response.json().catch(() => undefined))
  }
  if (!response.body) throw new Error('The event stream has no body.')

  onOpen()

  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  const parser = new EventStreamParser()

  try {
    for (;;) {
      const { done, value } = await reader.read()
      if (done) return

      for (const e of parser.push(decoder.decode(value, { stream: true }))) onEvent(e)
    }
  } finally {
    reader.releaseLock()
  }
}

/**
 * Keeps the event stream open until `signal` aborts: after it drops, it opens again
 * after 1 s, 2 s, 4 s and so on up to a minute, from 1 s again once it was open. It stops
 * for good once the account is signed out.
 */
export async function followEvents(
  session: Session,
  {
    signal,
    onOpen,
    onEvent,
    fetch: impl,
    sleep = defaultSleep,
  }: {
    signal: AbortSignal
    /** Opened, the first time or again: what it missed while down is not replayed. */
    onOpen(): void
    onEvent(e: LiveEvent): void
    fetch?: FetchLike
    sleep?: (ms: number, signal: AbortSignal) => Promise<void>
  },
): Promise<void> {
  let failures = 0

  while (!signal.aborted) {
    try {
      await readEventStream(session, {
        signal,
        fetch: impl,
        onEvent,
        onOpen: () => {
          failures = 0
          onOpen()
        },
      })
    } catch (e) {
      if (e instanceof SignedOutError || signal.aborted) return
    }

    failures++
    await sleep(backoff(failures), signal)
  }
}

function defaultSleep(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    if (signal.aborted) {
      resolve()
      return
    }

    const done = () => {
      clearTimeout(timer)
      signal.removeEventListener('abort', done)
      resolve()
    }
    const timer = setTimeout(done, ms)
    signal.addEventListener('abort', done)
  })
}
