import Feather from '@expo/vector-icons/Feather'
import { useRouter } from 'expo-router'
import { StyleSheet, View } from 'react-native'

import { useAccountManager, useAccounts } from '@/accounts/AccountsProvider'
import type { Account } from '@/accounts/store'
import { Button } from '@/components/Button'
import { Card } from '@/components/Card'
import { Row } from '@/components/Row'
import { Screen } from '@/components/Screen'
import { useColors } from '@/theme/colors'

function detail(a: Account, active: boolean): string {
  const parts = [a.email ? a.host : 'Signed in by pairing code']
  if (a.signedOut) parts.push('Signed out on this phone')
  if (active) parts.push('In use')
  return parts.join('. ')
}

/** The account switcher: every account on the phone, across servers, and adding one. */
export default function AccountsScreen() {
  const { accounts, active } = useAccounts()
  const manager = useAccountManager()
  const router = useRouter()
  const colors = useColors()

  const choose = async (id: string) => {
    await manager.switchTo(id)
    // The other account's pages are not this one's: back to its home.
    if (router.canDismiss()) router.dismissAll()
    router.replace('/')
  }

  return (
    <Screen>
      <Card>
        {accounts.map((a, i) => {
          const isActive = a.id === active?.id
          return (
            <View key={a.id}>
              {i > 0 && <View style={[styles.rule, { backgroundColor: colors.border }]} />}
              <Row
                title={a.email ?? a.host}
                detail={detail(a, isActive)}
                selected={isActive}
                hint={isActive ? undefined : 'Switches to this account'}
                onPress={() => void choose(a.id)}
                end={
                  isActive ? (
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
            </View>
          )
        })}
      </Card>
      <Button label="Add an account" variant="secondary" onPress={() => router.push('/add')} />
    </Screen>
  )
}

const styles = StyleSheet.create({
  rule: { height: StyleSheet.hairlineWidth },
})
