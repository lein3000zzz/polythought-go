import { useEffect, useState } from 'react'

import { useAppActive } from './appState'

/**
 * The time now, moving on every `every` milliseconds while the app is in front, and as it
 * comes back, so "5 min ago" stays true.
 */
export function useNow(every = 30_000): number {
  const [now, setNow] = useState(() => Date.now())
  const active = useAppActive()

  useEffect(() => {
    if (!active) return

    const tick = () => setNow(Date.now())
    const first = setTimeout(tick, 0)
    const timer = setInterval(tick, every)
    return () => {
      clearTimeout(first)
      clearInterval(timer)
    }
  }, [active, every])

  return now
}
