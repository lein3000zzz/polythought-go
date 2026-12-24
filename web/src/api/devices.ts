import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { api, call, type Schemas } from './client'
import { keys } from './keys'

export type Device = Schemas['Device']
export type Pairing = Schemas['Pairing']

/** How often to look for the phone while a pairing code is out. */
const pairPoll = 3_000

/**
 * Your phones signed in with the companion app, the newest first. While `waiting` says so
 * of the list, it looks again every few seconds, to notice a phone pairing.
 */
export function useDevices(waiting?: (devices?: Device[]) => boolean) {
  return useQuery({
    queryKey: keys.devices,
    queryFn: async () => (await call(api.GET('/me/devices'))).devices,
    refetchInterval: (query) => (waiting?.(query.state.data) ? pairPoll : false),
  })
}

/** Makes a code that signs one phone in, once, for ten minutes; a new one replaces the last. */
export function useCreatePairing() {
  return useMutation({
    mutationFn: () => call(api.POST('/me/devices/pairing')),
  })
}

/** Signs a phone out: its tokens end at once. */
export function useRevokeDevice() {
  const queryClient = useQueryClient()

  return useMutation({
    mutationFn: (id: string) => call(api.DELETE('/me/devices/{id}', { params: { path: { id } } })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.devices }),
  })
}

/**
 * Sends a test alert to a phone that takes alerts. It succeeds once the phone's push service
 * took it. A phone whose push service no longer knows it stops taking alerts, so the list is
 * fetched again either way.
 */
export function useTestDevicePush() {
  const queryClient = useQueryClient()

  return useMutation({
    mutationFn: (id: string) =>
      call(api.POST('/me/devices/{id}/push/test', { params: { path: { id } } })),
    onSettled: () => queryClient.invalidateQueries({ queryKey: keys.devices }),
  })
}
