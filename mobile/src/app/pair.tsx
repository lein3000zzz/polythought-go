import { Redirect, useLocalSearchParams, useRouter } from 'expo-router'

import { parsePairingLink } from '@/accounts/server'
import { Banner } from '@/components/Banner'
import { Button } from '@/components/Button'
import { Screen } from '@/components/Screen'

/**
 * A pairing link opened from outside the app, such as the QR code scanned with Android's
 * camera: read as strictly as the app's own scanner reads it. Nothing happens until the
 * user signs in on the next page, which shows the server.
 */
export default function PairScreen() {
  const params = useLocalSearchParams<{ server?: string; code?: string }>()
  const router = useRouter()

  const query = Object.entries(params)
    .map(([k, v]) => `${encodeURIComponent(k)}=${encodeURIComponent(String(v))}`)
    .join('&')
  const pairing = parsePairingLink(`polythought://pair?${query}`)

  if (pairing.ok) {
    return (
      <Redirect
        href={{
          pathname: '/add/sign-in',
          params: { server: pairing.value.server.origin, code: pairing.value.code },
        }}
      />
    )
  }

  return (
    <Screen>
      <Banner tone="danger" text={pairing.error} />
      <Button label="Add an account" onPress={() => router.replace('/add')} />
    </Screen>
  )
}
