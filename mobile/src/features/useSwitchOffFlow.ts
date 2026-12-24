import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Alert } from 'react-native'

import { useApi } from '@/api/AccountData'
import { call } from '@/api/client'
import { errorMessage } from '@/api/errors'
import { keys } from '@/api/keys'
import { useSwitchOff } from '@/api/queries'

/**
 * Switching a workflow off, which lowers risk and needs no signature: confirmed first,
 * and when it has live orders resting, the user picks whether they are cancelled too.
 */
export function useSwitchOffFlow() {
  const api = useApi()
  const queryClient = useQueryClient()
  const switchOff = useSwitchOff()
  const [checking, setChecking] = useState<string | null>(null)

  const start = async (id: string, name: string) => {
    setChecking(id)
    let resting = 0
    try {
      const setup = await queryClient.fetchQuery({
        queryKey: keys.setup(id),
        queryFn: () =>
          call(api.GET('/workflows/{id}/trading/setup', { params: { path: { id } } })),
        staleTime: 0,
      })
      resting = setup.resting
    } catch (e) {
      Alert.alert('Could not switch it off', errorMessage(e))
      return
    } finally {
      setChecking(null)
    }

    const go = (cancelOrders: boolean) => switchOff.mutate({ id, cancelOrders })

    if (resting === 0) {
      Alert.alert(`Switch off ${name}?`, 'It stops running until it is switched on again.', [
        { text: 'Cancel', style: 'cancel' },
        { text: 'Switch off', style: 'destructive', onPress: () => go(false) },
      ])
      return
    }

    const orders = resting === 1 ? '1 live order' : `${resting} live orders`
    Alert.alert(
      `Switch off ${name}?`,
      `It stops running until it is switched on again. It has ${orders} resting on the book.`,
      [
        { text: 'Cancel', style: 'cancel' },
        { text: 'Switch off, keep orders', onPress: () => go(false) },
        { text: 'Switch off, cancel orders', style: 'destructive', onPress: () => go(true) },
      ],
    )
  }

  return {
    start: (id: string, name: string) => void start(id, name),
    busyWith: checking ?? (switchOff.isPending ? switchOff.variables.id : null),
    error: switchOff.isError ? errorMessage(switchOff.error) : undefined,
  }
}
