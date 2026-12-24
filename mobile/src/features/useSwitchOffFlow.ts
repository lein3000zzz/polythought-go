import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'

import { useApi } from '@/api/AccountData'
import { call } from '@/api/client'
import { errorMessage } from '@/api/errors'
import { keys } from '@/api/keys'
import { useSwitchOff } from '@/api/queries'
import { useAsk } from '@/components/Ask'

/**
 * Switching a workflow off, which lowers risk and needs no signature: confirmed first,
 * and when it has live orders resting, the user picks whether they are cancelled too.
 */
export function useSwitchOffFlow() {
  const api = useApi()
  const queryClient = useQueryClient()
  const switchOff = useSwitchOff()
  const ask = useAsk()
  const [checking, setChecking] = useState<string | null>(null)

  const start = async (id: string, name: string) => {
    setChecking(id)
    // Not known when the server does not say: switching off lowers risk, so it goes on.
    let resting: number | undefined
    try {
      const setup = await queryClient.fetchQuery({
        queryKey: keys.setup(id),
        queryFn: () => call(api.GET('/workflows/{id}/trading/setup', { params: { path: { id } } })),
        staleTime: 0,
        retry: false,
      })
      resting = setup.resting
    } catch {
      resting = undefined
    } finally {
      setChecking(null)
    }

    const go = (cancelOrders: boolean) => switchOff.mutate({ id, cancelOrders })
    const title = `Switch off ${name}?`
    const stops = 'It stops running until it is switched on again.'

    if (resting === 0) {
      ask({
        title,
        message: stops,
        choices: [{ label: 'Switch it off', destructive: true, onPress: () => go(false) }],
      })
      return
    }

    const orders =
      resting === undefined
        ? 'It may have live orders resting on the book: the server did not say.'
        : `It has ${resting === 1 ? '1 live order' : `${resting} live orders`} resting on the book.`

    ask({
      title,
      message: `${stops} ${orders}`,
      choices: [
        { label: 'Switch off, cancel orders', destructive: true, onPress: () => go(true) },
        { label: 'Switch off, keep orders', onPress: () => go(false) },
      ],
    })
  }

  return {
    start: (id: string, name: string) => void start(id, name),
    busyWith: checking ?? (switchOff.isPending ? switchOff.variables.id : null),
    error: switchOff.isError ? errorMessage(switchOff.error) : undefined,
    notice: leftNotice(switchOff.data?.left),
  }
}

/** What to say of the orders it was to cancel, unless none is left. */
function leftNotice(left: number | 'unknown' | undefined): string | undefined {
  if (!left) return undefined
  if (left === 'unknown') {
    return 'The workflow is off. Whether its live orders were all cancelled is not known: look at its page.'
  }
  return left === 1
    ? 'The workflow is off, but 1 live order is still resting: Polymarket did not cancel it.'
    : `The workflow is off, but ${left} live orders are still resting: Polymarket did not cancel them.`
}
