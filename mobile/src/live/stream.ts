import { ApiError, SignedOutError } from '@/api/errors'
import type { Session } from '@/api/session'

import { backoff, EventStreamParser, type LiveEvent } from './events'

/**
 * How long the stream may say nothing: the server sends a ping every 15 seconds, so past
 * this the connection is gone, though nothing said so.
 */
export const silence = 40_000

/**
 * Reads the account's event stream until it ends, the server drops it or goes silent, or
 * `signal` aborts it. The app's fetch, Expo's, gives the body as it comes.
 */
export async function readEventStream(
  session: Session,
  { signal, onOpen, onEvent }: { signal: AbortSignal; onOpen(): void; onEvent(e: LiveEvent): void },
): Promise<void> {
  const { response, close } = await session.stream(`${session.server}/api/v1/events`, {
    headers: { Accept: 'text/event-stream' },
    signal,
  })

  let timer: ReturnType<typeof setTimeout> | undefined
  // Asked to stop, it stops now, whatever becomes of the reading.
  let stop: () => void = () => undefined
  const stopped = new Promise<{ done: true; value: undefined }>((resolve) => {
    stop = () => resolve({ done: true, value: undefined })
  })
  signal.addEventListener('abort', stop)
  if (signal.aborted) stop()

  try {
    if (!response.ok) throw new ApiError(response.status, undefined)
    if (!response.body) throw new Error('The event stream has no body.')

    onOpen()

    const reader = response.body.getReader()
    const decoder = new TextDecoder()
    const parser = new EventStreamParser()

    for (;;) {
      const reading = reader.read()
      reading.catch(() => undefined)
      // Not left to the reader to end: a dead connection may never tell it.
      const quiet = new Promise<never>((_, reject) => {
        timer = setTimeout(() => reject(new Error('The event stream went silent.')), silence)
      })

      const { done, value } = await Promise.race([stopped, reading, quiet])
      clearTimeout(timer)
      if (done || signal.aborted) return

      for (const e of parser.push(decoder.decode(value, { stream: true }))) onEvent(e)
    }
  } finally {
    clearTimeout(timer)
    signal.removeEventListener('abort', stop)
    close()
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
    sleep = defaultSleep,
  }: {
    signal: AbortSignal
    /** Opened, the first time or again: what it missed while down is not replayed. */
    onOpen(): void
    onEvent(e: LiveEvent): void
    sleep?: (ms: number, signal: AbortSignal) => Promise<void>
  },
): Promise<void> {
  let failures = 0

  while (!signal.aborted) {
    try {
      await readEventStream(session, {
        signal,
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
