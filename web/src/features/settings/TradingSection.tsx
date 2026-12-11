import { useState } from 'react'
import { toast } from 'sonner'

import { useMe, useSetMarketCaps } from '@/api/auth'
import type { Schemas } from '@/api/client'
import { ErrorAlert } from '@/components/ErrorAlert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Skeleton } from '@/components/ui/skeleton'

import { jumpId } from './pages'

/**
 * Your cap on one market, across all your workflows: paper and live apart, each off until
 * set. Every buy is checked against it as it is placed, whatever places it.
 */
export function TradingSection() {
  const me = useMe()

  return (
    <section id={jumpId('market-cap')} className="flex flex-col gap-4">
      <div className="flex flex-col gap-1">
        <h2 className="font-medium">Most in one market, across all my workflows</h2>
        <p className="text-sm text-muted-foreground">
          The Risk guard caps one workflow. This caps them all together, so two workflows cannot
          pile into the same market. A market counts both its outcomes: what your workflows hold
          there, at what they paid, and what their buys resting on the book may still spend. A buy
          that would go over is refused, saying why. Sells always go.
        </p>
        <p className="text-sm text-muted-foreground">
          Empty is no cap. Only you change it, here: agents and API tokens read it but cannot change
          it.
        </p>
      </div>

      {me.isPending && <Skeleton className="h-24" />}
      {me.data && <MarketCapsForm caps={me.data.marketCaps ?? {}} />}
    </section>
  )
}

function MarketCapsForm({ caps }: { caps: Schemas['MarketCaps'] }) {
  const set = useSetMarketCaps()
  const [paper, setPaper] = useState(caps.paper ?? '')
  const [live, setLive] = useState(caps.live ?? '')

  const read = (text: string) => (text.trim() === '' ? undefined : text.trim())
  const changed = read(paper) !== caps.paper || read(live) !== caps.live

  return (
    <form
      aria-label="Most in one market"
      className="flex flex-col gap-4"
      onSubmit={(e) => {
        e.preventDefault()
        set.mutate(
          { paper: read(paper), live: read(live) },
          { onSuccess: () => toast.success('Your cap on one market is saved') },
        )
      }}
    >
      {set.isError && <ErrorAlert error={set.error} />}

      <div className="grid gap-4 sm:grid-cols-2">
        <div className="flex flex-col gap-2">
          <Label htmlFor="market-cap-paper">On paper, $</Label>
          <Input
            id="market-cap-paper"
            inputMode="decimal"
            placeholder="No cap"
            value={paper}
            onChange={(e) => setPaper(e.target.value)}
          />
        </div>
        <div className="flex flex-col gap-2">
          <Label htmlFor="market-cap-live">Live, $</Label>
          <Input
            id="market-cap-live"
            inputMode="decimal"
            placeholder="No cap"
            value={live}
            onChange={(e) => setLive(e.target.value)}
          />
        </div>
      </div>

      <div>
        <Button type="submit" disabled={!changed || set.isPending}>
          Save
        </Button>
      </div>
    </form>
  )
}
