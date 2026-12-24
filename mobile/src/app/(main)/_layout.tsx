import Feather from '@expo/vector-icons/Feather'
import { Tabs } from 'expo-router/tabs'

import { AccountButton } from '@/components/AccountButton'
import { font, useColors } from '@/theme/colors'

type Icon = 'home' | 'git-branch' | 'settings'

/** The signed-in account's pages, a tab each, with the account switcher at the top. */
export default function MainLayout() {
  const colors = useColors()

  const icon =
    (name: Icon) =>
    ({ focused, size }: { focused: boolean; size: number }) => (
      <Feather
        name={name}
        size={size}
        color={focused ? colors.foreground : colors.mutedForeground}
      />
    )

  return (
    <Tabs
      screenOptions={{
        headerTitleStyle: { ...font.semibold, color: colors.foreground },
        headerStyle: { backgroundColor: colors.background },
        headerShadowVisible: false,
        headerRight: () => <AccountButton />,
        tabBarActiveTintColor: colors.foreground,
        tabBarInactiveTintColor: colors.mutedForeground,
        tabBarStyle: { backgroundColor: colors.background, borderTopColor: colors.border },
        tabBarLabelStyle: font.medium,
        sceneStyle: { backgroundColor: colors.background },
      }}
    >
      <Tabs.Screen name="index" options={{ title: 'Home', tabBarIcon: icon('home') }} />
      <Tabs.Screen
        name="workflows"
        options={{ title: 'Workflows', tabBarIcon: icon('git-branch') }}
      />
      <Tabs.Screen name="settings" options={{ title: 'Settings', tabBarIcon: icon('settings') }} />
    </Tabs>
  )
}
