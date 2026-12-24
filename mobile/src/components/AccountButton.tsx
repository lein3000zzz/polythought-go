import { useRouter } from 'expo-router'
import { Pressable, StyleSheet, View } from 'react-native'

import { useAccounts } from '@/accounts/AccountsProvider'
import { accountLabel } from '@/accounts/store'
import { useColors } from '@/theme/colors'

import { Text } from './Text'

/** The account in use, as a round initial at the top; it opens the account switcher. */
export function AccountButton() {
  const { active } = useAccounts()
  const router = useRouter()
  const colors = useColors()

  if (!active) return null

  const initial = (active.email ?? active.host).charAt(0).toUpperCase()

  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={`Account: ${accountLabel(active)}`}
      accessibilityHint="Switches or adds an account"
      onPress={() => router.push('/accounts')}
      hitSlop={8}
      style={styles.button}
    >
      <View style={[styles.circle, { backgroundColor: colors.primary }]}>
        <Text variant="strong" color="primaryForeground">
          {initial}
        </Text>
      </View>
    </Pressable>
  )
}

const styles = StyleSheet.create({
  button: { minWidth: 48, minHeight: 48, alignItems: 'center', justifyContent: 'center' },
  circle: {
    minWidth: 32,
    minHeight: 32,
    borderRadius: 16,
    alignItems: 'center',
    justifyContent: 'center',
    paddingHorizontal: 6,
  },
})
