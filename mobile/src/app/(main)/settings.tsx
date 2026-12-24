import Feather from '@expo/vector-icons/Feather'
import Constants from 'expo-constants'
import { useRouter } from 'expo-router'
import { useState } from 'react'
import { Alert, StyleSheet, View } from 'react-native'

import { useAccountManager, useAccounts } from '@/accounts/AccountsProvider'
import { RevokeFailedError } from '@/accounts/manager'
import { accountLabel } from '@/accounts/store'
import { useAccountData } from '@/api/AccountData'
import { errorMessage } from '@/api/errors'
import { useServerVersion } from '@/api/queries'
import { appCompatibility } from '@/api/version'
import { Banner } from '@/components/Banner'
import { Button } from '@/components/Button'
import { Card } from '@/components/Card'
import { Row } from '@/components/Row'
import { Screen } from '@/components/Screen'
import { Text } from '@/components/Text'
import { useLock } from '@/lock/LockProvider'
import { lockAfterLabel, lockChoices } from '@/lock/timing'
import { useColors } from '@/theme/colors'

/** Settings: the accounts, the app lock, and the versions of the app and the server. */
export default function SettingsScreen() {
  return (
    <Screen>
      <AccountSection />
      <LockSection />
      <AboutSection />
    </Screen>
  )
}

function AccountSection() {
  const { account } = useAccountData()
  const { accounts } = useAccounts()
  const manager = useAccountManager()
  const router = useRouter()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()

  const signOut = async (force: boolean) => {
    setBusy(true)
    setError(undefined)
    try {
      await manager.signOut(account.id, { force })
      if (router.canDismiss()) router.dismissAll()
      router.replace('/')
    } catch (e) {
      setBusy(false)
      if (e instanceof RevokeFailedError) {
        Alert.alert(
          'Could not reach the server',
          'The phone stays signed in on the server until you sign it out at Settings, Devices in ' +
            'a browser. Remove the account from this phone anyway?',
          [
            { text: 'Cancel', style: 'cancel' },
            { text: 'Remove', style: 'destructive', onPress: () => void signOut(true) },
          ],
        )
        return
      }
      setError(errorMessage(e))
    }
  }

  const confirm = () =>
    Alert.alert(
      'Sign out of this account?',
      'The server signs this phone out, and the phone forgets the account, its key and its data.',
      [
        { text: 'Cancel', style: 'cancel' },
        { text: 'Sign out', style: 'destructive', onPress: () => void signOut(false) },
      ],
    )

  return (
    <Card title="Account">
      <Text>{accountLabel(account)}</Text>
      <Text variant="small" color="mutedForeground">
        This phone is {account.deviceName} on the server.
      </Text>
      <Button
        label={accounts.length > 1 ? 'Switch or add an account' : 'Add an account'}
        variant="secondary"
        onPress={() => router.push(accounts.length > 1 ? '/accounts' : '/add')}
      />
      <Button label="Sign out" variant="destructive" busy={busy} onPress={confirm} />
      {error && <Banner tone="danger" text={error} />}
    </Card>
  )
}

function LockSection() {
  const lock = useLock()
  const colors = useColors()

  return (
    <Card title="App lock">
      <Text color="mutedForeground">
        The app locks as it starts, and after this long in the background. Your fingerprint,
        face or screen lock opens it.
      </Text>
      <View accessibilityRole="radiogroup">
        {lockChoices.map((m) => {
          const selected = lock.lockAfter === m
          return (
            <Row
              key={m}
              title={lockAfterLabel(m)}
              radio
              selected={selected}
              onPress={() => lock.setLockAfter(m)}
              end={
                selected ? (
                  <Feather
                    name="check"
                    size={22}
                    color={colors.foreground}
                    accessibilityElementsHidden
                    importantForAccessibility="no"
                  />
                ) : null
              }
            />
          )
        })}
      </View>
    </Card>
  )
}

function AboutSection() {
  const server = useServerVersion()

  const serverText = server.data
    ? server.data.version === 'dev'
      ? 'Development build'
      : server.data.version
    : server.isError
      ? errorMessage(server.error)
      : 'Checking…'

  return (
    <Card title="About">
      <View style={styles.pairs}>
        <Text color="mutedForeground">App</Text>
        <Text>{Constants.expoConfig?.version ?? 'unknown'}</Text>
        <Text color="mutedForeground">Server</Text>
        <Text>{serverText}</Text>
        <Text color="mutedForeground">API level</Text>
        <Text>{appCompatibility}</Text>
      </View>
    </Card>
  )
}

const styles = StyleSheet.create({
  pairs: { gap: 4 },
})
