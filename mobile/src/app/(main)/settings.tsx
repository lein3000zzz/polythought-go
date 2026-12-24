import Feather from '@expo/vector-icons/Feather'
import Constants from 'expo-constants'
import { useRouter } from 'expo-router'
import { useState } from 'react'
import { StyleSheet, View } from 'react-native'

import { useAccountManager, useAccounts } from '@/accounts/AccountsProvider'
import { RevokeFailedError } from '@/accounts/manager'
import { accountLabel } from '@/accounts/store'
import { perAccount, useAccountData } from '@/api/AccountData'
import { errorMessage } from '@/api/errors'
import { useServerVersion } from '@/api/queries'
import { appCompatibility } from '@/api/version'
import { useAsk } from '@/components/Ask'
import { Banner } from '@/components/Banner'
import { Button } from '@/components/Button'
import { Card } from '@/components/Card'
import { Row } from '@/components/Row'
import { Screen } from '@/components/Screen'
import { Text } from '@/components/Text'
import { UpdateNotice } from '@/components/UpdateNotice'
import { useLock } from '@/lock/LockProvider'
import { lockAfterLabel, lockChoices } from '@/lock/timing'
import { useColors } from '@/theme/colors'

/** Settings: the accounts, the app lock, and the versions of the app and the server. */
export default perAccount(function SettingsScreen() {
  return (
    <Screen>
      <AccountSection />
      <LockSection />
      <AboutSection />
      <UpdateNotice />
    </Screen>
  )
})

function AccountSection() {
  const { account } = useAccountData()
  const { accounts } = useAccounts()
  const manager = useAccountManager()
  const router = useRouter()
  const ask = useAsk()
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
        ask({
          title: 'Could not reach the server',
          message:
            `This phone stays signed in to ${accountLabel(account)} until you sign it out at ` +
            'Settings, Devices in a browser. Remove the account from this phone anyway?',
          choices: [{ label: 'Remove', destructive: true, onPress: () => void signOut(true) }],
        })
        return
      }
      setError(errorMessage(e))
    }
  }

  const confirm = () =>
    ask({
      title: 'Sign out of this account?',
      message:
        `The server signs this phone out of ${accountLabel(account)}, and the phone forgets ` +
        'the account, its key and its data.',
      choices: [{ label: 'Sign out now', destructive: true, onPress: () => void signOut(false) }],
    })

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
        The app locks as it starts, and after this long in the background. Your fingerprint, face or
        screen lock opens it.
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

  const version = Constants.expoConfig?.version ?? 'unknown'
  const signedWith: unknown = Constants.expoConfig?.extra?.signedWith
  // One to try, not a release.
  const appText =
    typeof signedWith === 'string' ? `${version}, signed with a ${signedWith}` : version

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
        <Text>{appText}</Text>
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
