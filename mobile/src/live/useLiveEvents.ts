import { useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef } from 'react'

import type { Session } from '@/api/session'
import { useAppActive } from '@/lib/appState'
import { useOnline } from '@/offline/online'

import { caughtUp, invalidations } from './events'
import { followEvents } from './stream'

/**
 * Reads the account's event stream while the app is in front and online, and fetches
 * again what each event changed. In the background it closes: alerts come by push, never
 * by a connection kept open.
 */
export function useLiveEvents(session: Session) {
  const queryClient = useQueryClient()
  const active = useAppActive()
  const online = useOnline()
  const openedBefore = useRef(false)

  useEffect(() => {
    if (!active || !online) return

    const abort = new AbortController()

    void followEvents(session, {
      signal: abort.signal,
      onOpen: () => {
        // The server does not replay events from while the stream was closed, in the
        // background, offline or dropped: what they change is fetched again.
        if (openedBefore.current) {
          for (const queryKey of caughtUp) void queryClient.invalidateQueries({ queryKey })
        }
        openedBefore.current = true
      },
      onEvent: (e) => {
        for (const queryKey of invalidations(e)) void queryClient.invalidateQueries({ queryKey })
      },
    })

    return () => abort.abort()
  }, [session, queryClient, active, online])
}
