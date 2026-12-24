import { DarkTheme, DefaultTheme, Stack, ThemeProvider, type Theme } from 'expo-router'
import * as SplashScreen from 'expo-splash-screen'
import { StatusBar } from 'expo-status-bar'
import { useEffect } from 'react'
import { useColorScheme } from 'react-native'
import { SafeAreaProvider } from 'react-native-safe-area-context'

import { AccountsProvider, useAccounts } from '@/accounts/AccountsProvider'
import { AccountDataProvider } from '@/api/AccountData'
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
  const { loaded, accounts, active } = useAccounts()
  const colors = useColors()
  const scheme = useColorScheme()

  useEffect(() => {
    if (loaded) void SplashScreen.hideAsync()
  }, [loaded])

  // The splash screen stays until the accounts are read, so the lock knows what to protect.
  if (!loaded) return null

  const signedIn = active && !active.signedOut ? active : undefined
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
            <Stack.Protected guard={signedIn !== undefined}>
              <Stack.Screen name="(main)" options={{ headerShown: false }} />
              <Stack.Screen name="workflow/[id]" options={{ title: 'Workflow' }} />
              <Stack.Screen name="held" options={{ title: 'Held actions' }} />
              <Stack.Screen name="failures" options={{ title: 'Failed runs' }} />
            </Stack.Protected>
            <Stack.Protected guard={active?.signedOut !== undefined}>
              <Stack.Screen name="signed-out" options={{ title: 'Signed out' }} />
            </Stack.Protected>
            <Stack.Screen name="add/index" options={{ title: 'Add an account' }} />
            <Stack.Screen name="add/scan" options={{ title: 'Scan the QR code' }} />
            <Stack.Screen name="add/sign-in" options={{ title: 'Sign in' }} />
            <Stack.Screen name="pair" options={{ title: 'Pair this phone' }} />
            <Stack.Protected guard={accounts.length > 0}>
              <Stack.Screen name="accounts" options={{ title: 'Accounts', presentation: 'modal' }} />
            </Stack.Protected>
          </Stack>
        </AccountDataProvider>
      </LockProvider>
    </ThemeProvider>
  )
}
