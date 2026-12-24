import { DarkTheme, DefaultTheme, Stack, ThemeProvider, type Theme } from 'expo-router'
import * as SplashScreen from 'expo-splash-screen'
import { StatusBar } from 'expo-status-bar'
import { useEffect } from 'react'
import { StyleSheet, useColorScheme, View } from 'react-native'
import { SafeAreaProvider } from 'react-native-safe-area-context'

import { AccountsProvider, useAccountManager, useAccounts } from '@/accounts/AccountsProvider'
import { AccountDataProvider } from '@/api/AccountData'
import { AskProvider } from '@/components/Ask'
import { Button } from '@/components/Button'
import { Text } from '@/components/Text'
import { LockProvider } from '@/lock/LockProvider'
import { watchConnection } from '@/offline/online'
import { font, useColors } from '@/theme/colors'

void SplashScreen.preventAutoHideAsync()
watchConnection()

export default function RootLayout() {
  return (
    <SafeAreaProvider>
      <AccountsProvider>
        <App />
      </AccountsProvider>
    </SafeAreaProvider>
  )
}

function App() {
  const { loaded, failed, accounts, active } = useAccounts()
  const manager = useAccountManager()
  const colors = useColors()
  const scheme = useColorScheme()

  useEffect(() => {
    if (loaded || failed) void SplashScreen.hideAsync()
  }, [loaded, failed])

  // The splash screen stays until the accounts are read, so the lock knows what to protect.
  if (!loaded) {
    if (!failed) return null

    return (
      <View style={[styles.failed, { backgroundColor: colors.background }]}>
        <Text>The accounts kept on this phone could not be read.</Text>
        <Button label="Try again" onPress={() => void manager.load()} />
      </View>
    )
  }

  const signedIn = active && !active.signedOut ? active : undefined
  // Where a page that is not there now leads, such as Home before any account is added.
  const start = signedIn ? '/' : active ? '/signed-out' : '/add'
  const base = scheme === 'dark' ? DarkTheme : DefaultTheme
  const theme: Theme = {
    ...base,
    colors: {
      primary: colors.primary,
      background: colors.background,
      card: colors.background,
      text: colors.foreground,
      border: colors.border,
      notification: colors.destructive,
    },
  }

  return (
    <ThemeProvider value={theme}>
      <StatusBar style="auto" />
      <LockProvider enabled={accounts.length > 0}>
        <AskProvider accountId={active?.id}>
          <AccountDataProvider account={signedIn}>
            <Stack
              screenOptions={{
                headerTitleStyle: { ...font.semibold, color: colors.foreground },
                headerTintColor: colors.foreground,
                headerStyle: { backgroundColor: colors.background },
                headerShadowVisible: false,
                contentStyle: { backgroundColor: colors.background },
              }}
            >
              <Stack.Protected guard={signedIn !== undefined} redirectTo={start}>
                <Stack.Screen name="(main)" options={{ headerShown: false }} />
                <Stack.Screen name="workflow/[id]" options={{ title: 'Workflow' }} />
                <Stack.Screen name="held" options={{ title: 'Held actions' }} />
                <Stack.Screen name="failures" options={{ title: 'Failed runs' }} />
              </Stack.Protected>
              <Stack.Protected guard={active?.signedOut !== undefined} redirectTo={start}>
                <Stack.Screen name="signed-out" options={{ title: 'Signed out' }} />
              </Stack.Protected>
              <Stack.Screen name="add/index" options={{ title: 'Add an account' }} />
              <Stack.Screen name="add/scan" options={{ title: 'Scan the QR code' }} />
              <Stack.Screen name="add/sign-in" options={{ title: 'Sign in' }} />
              <Stack.Screen name="pair" options={{ title: 'Pair this phone' }} />
              <Stack.Protected guard={accounts.length > 0} redirectTo={start}>
                <Stack.Screen
                  name="accounts"
                  options={{ title: 'Accounts', presentation: 'modal' }}
                />
              </Stack.Protected>
            </Stack>
          </AccountDataProvider>
        </AskProvider>
      </LockProvider>
    </ThemeProvider>
  )
}

const styles = StyleSheet.create({
  failed: { flex: 1, justifyContent: 'center', padding: 24, gap: 16 },
})
