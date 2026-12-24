import type { QueryKey } from '@tanstack/react-query'

import { keys } from '@/api/keys'

/** An event from GET /api/v1/events: its name, and its data, JSON. */
export type LiveEvent = { event: string; data: string }

/**
 * Reads a text/event-stream as it comes, in chunks cut anywhere: events end at a blank
 * line, comment lines (":") keep the stream open, and a data field may span lines.
 */
export class EventStreamParser {
  private buffer = ''
  private event = ''
  private data: string[] = []

  push(chunk: string): LiveEvent[] {
    this.buffer += chunk
    const out: LiveEvent[] = []

    for (;;) {
      const end = this.buffer.search(/\r\n|\r|\n/)
      if (end < 0) break

      const line = this.buffer.slice(0, end)
      const newline = this.buffer.startsWith('\r\n', end) ? 2 : 1
      // A \r at the very end may be half of \r\n: wait for what follows.
      if (newline === 1 && this.buffer[end] === '\r' && end === this.buffer.length - 1) break
      this.buffer = this.buffer.slice(end + newline)

      const e = this.line(line)
      if (e) out.push(e)
    }

    return out
  }

  private line(line: string): LiveEvent | undefined {
    if (line === '') {
      const e =
        this.data.length > 0
          ? { event: this.event || 'message', data: this.data.join('\n') }
          : undefined
      this.event = ''
      this.data = []
      return e
    }

    if (line.startsWith(':')) return undefined

    const colon = line.indexOf(':')
    const field = colon < 0 ? line : line.slice(0, colon)
    let value = colon < 0 ? '' : line.slice(colon + 1)
    if (value.startsWith(' ')) value = value.slice(1)

    if (field === 'event') this.event = value
    else if (field === 'data') this.data.push(value)

    return undefined
  }
}

function workflowOf(data: string): string | undefined {
  try {
    const v: unknown = JSON.parse(data)
    if (
      typeof v === 'object' &&
      v !== null &&
      'workflowId' in v &&
      typeof v.workflowId === 'string'
    ) {
      return v.workflowId
    }
  } catch {
    // Not JSON: what it changes is not known.
  }
  return undefined
}

/** What an event may have changed, for those queries to be fetched again. */
export function invalidations({ event, data }: LiveEvent): QueryKey[] {
  switch (event) {
    case 'execution': {
      const id = workflowOf(data)
      return id ? [keys.stats, keys.executions(id)] : [keys.stats, keys.workflows]
    }
    case 'order': {
      const id = workflowOf(data)
      return id ? [keys.stats, keys.orders(id), keys.trading(id)] : [keys.stats, keys.workflows]
    }
    case 'workflow': {
      const id = workflowOf(data)
      return id ? [keys.stats, keys.workflow(id)] : [keys.stats, keys.workflows]
    }
    case 'confirmation':
      return [keys.confirmations]
    case 'kill_switch':
      return [keys.me]
    default:
      return []
  }
}

/**
 * What to fetch again as the stream opens: what changed while it was down is not replayed.
 * The version too, as a server back up may be another one.
 */
export const caughtUp: QueryKey[] = [
  keys.me,
  keys.stats,
  keys.confirmations,
  keys.workflows,
  keys.version,
]

/** The wait before trying again after a stream failed `attempt` times: 1 s, 2 s, 4 s, up to a minute. */
export function backoff(attempt: number): number {
  return Math.min(60_000, 1000 * 2 ** Math.max(0, attempt - 1))
}
