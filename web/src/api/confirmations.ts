import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { api, call, type Schemas } from './client'
import { keys } from './keys'

export type Confirmation = Schemas['Confirmation']

/**
 * How often the list is looked at again without the event stream: it says at once when
 * one is asked, decided or expires, and the list is looked at again each time it opens
 * again after a drop (useLiveEvents). So this only covers a stream that stays down.
 */
export const confirmationsFallback = 5 * 60_000

/**
 * Your tokens' and agents' live actions, waiting for you or ended. The live event
 * stream brings one an agent asks for while you are here.
 */
export function useConfirmations() {
  return useQuery({
    queryKey: keys.confirmations,
    queryFn: async () => (await call(api.GET('/me/confirmations'))).confirmations,
    refetchInterval: confirmationsFallback,
  })
}

/** The ones still waiting for you. */
export function usePendingConfirmations() {
  const list = useConfirmations()

  return { ...list, data: list.data?.filter((c) => c.status === 'pending') }
}

export function useConfirm() {
  const queryClient = useQueryClient()

  return useMutation({
    mutationFn: (id: string) =>
      call(api.POST('/me/confirmations/{id}/confirm', { params: { path: { id } } })),
    // It is carried out in the background: look again shortly, for how it ended.
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: keys.confirmations })
      setTimeout(() => void queryClient.invalidateQueries({ queryKey: keys.confirmations }), 2_000)
    },
  })
}

export function useRefuse() {
  const queryClient = useQueryClient()

  return useMutation({
    mutationFn: (id: string) =>
      call(api.POST('/me/confirmations/{id}/refuse', { params: { path: { id } } })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.confirmations }),
  })
}

/** Which live actions of your tokens and agents wait for you, the switches named, at a browser only. */
export function useSetLiveConfirm() {
  const queryClient = useQueryClient()

  return useMutation({
    mutationFn: (body: Schemas['LiveConfirmRequest']) =>
      call(api.PUT('/me/live-confirm', { body })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.me }),
  })
}
