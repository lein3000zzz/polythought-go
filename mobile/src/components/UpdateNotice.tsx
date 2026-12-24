import Constants from 'expo-constants'
import { useEffect, useState } from 'react'
import { Linking } from 'react-native'

import { accountStore } from '@/accounts/store'
import { useServerVersion } from '@/api/queries'
import { releasePage, updateTo } from '@/features/update'

import { Button } from './Button'
import { Card } from './Card'
import { Text } from './Text'

/**
 * Says that the server's version is newer than the app's, from the server's own answer, and
 * leads to its page. On Home it can be put away, until there is a newer one still.
 */
export function UpdateNotice({ dismissible = false }: { dismissible?: boolean }) {
  const server = useServerVersion()
  const to = server.data && updateTo(server.data.version, Constants.expoConfig?.version ?? '')

  // The one put away; undefined until it is read, so the notice does not show for a moment.
  const [dismissed, setDismissed] = useState<string | null>()
  useEffect(() => {
    if (!dismissible) return
    let live = true
    accountStore.dismissedUpdate().then(
      (v) => live && setDismissed(v),
      () => live && setDismissed(null),
    )
    return () => {
      live = false
    }
  }, [dismissible])

  if (!to || (dismissible && (dismissed === undefined || dismissed === to))) return null

  const dismiss = () => {
    setDismissed(to)
    // Not kept, it shows again next time.
    accountStore.setDismissedUpdate(to).catch(() => undefined)
  }

  return (
    <Card>
      <Text>Version {to} of the app is out: your server runs it already.</Text>
      <Button
        label={`Get version ${to}`}
        hint="Opens its page on GitHub in your browser"
        variant="secondary"
        onPress={() => void Linking.openURL(releasePage(to)).catch(() => undefined)}
      />
      {dismissible && <Button label="Not now" variant="ghost" onPress={dismiss} />}
    </Card>
  )
}
