import { useRouter } from 'expo-router'

import { useAccountManager, useAccounts } from '@/accounts/AccountsProvider'
import { accountLabel } from '@/accounts/store'
import { signedOutMessages } from '@/api/errors'
import { Button } from '@/components/Button'
import { Card } from '@/components/Card'
import { Screen } from '@/components/Screen'
import { Text } from '@/components/Text'

/** The account in use was signed out on this phone: sign in again, switch, or remove it. */
export default function SignedOutScreen() {
  const { active, accounts } = useAccounts()
  const manager = useAccountManager()
  const router = useRouter()

  if (!active?.signedOut) return null

  return (
    <Screen>
      <Card>
        <Text variant="title">Signed out on this phone</Text>
        <Text variant="strong">{accountLabel(active)}</Text>
        <Text>{signedOutMessages[active.signedOut.reason]}</Text>
        <Text color="mutedForeground">
          What the app kept of this account, its key and its data, is gone from the phone.
        </Text>
      </Card>
      <Button
        label="Sign in again"
        onPress={() =>
          router.push({
            pathname: '/add/sign-in',
            params: { server: active.server, replaces: active.id },
          })
        }
      />
      {accounts.length > 1 && (
        <Button
          label="Switch to another account"
          variant="secondary"
          onPress={() => router.push('/accounts')}
        />
      )}
      <Button
        label="Remove this account"
        variant="ghost"
        onPress={() => void manager.signOut(active.id, { force: true })}
      />
    </Screen>
  )
}
