import { useEffect, useState } from 'react'

/** The time now, moving on every `every` milliseconds, so "5 min ago" stays true. */
export function useNow(every = 30_000): number {
  const [now, setNow] = useState(() => Date.now())

  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), every)
    return () => clearInterval(timer)
  }, [every])

  return now
}
