import type { ReactNode } from 'react'
import { RefreshControl, ScrollView, StyleSheet } from 'react-native'
import { SafeAreaView } from 'react-native-safe-area-context'

import { useColors } from '@/theme/colors'

type Props = {
  children: ReactNode
  /** Pull to refresh. */
  onRefresh?: () => void
  refreshing?: boolean
  /** The navigator draws the top edge: a header or tabs above. */
  edges?: ('top' | 'bottom')[]
}

/** A scrolling page in the theme's colours, clear of the system bars. */
export function Screen({ children, onRefresh, refreshing = false, edges = ['bottom'] }: Props) {
  const colors = useColors()

  return (
    <SafeAreaView style={[styles.fill, { backgroundColor: colors.background }]} edges={edges}>
      <ScrollView
        testID="page"
        contentContainerStyle={styles.content}
        keyboardShouldPersistTaps="handled"
        refreshControl={
          onRefresh ? (
            <RefreshControl
              refreshing={refreshing}
              onRefresh={onRefresh}
              colors={[colors.foreground]}
              progressBackgroundColor={colors.card}
            />
          ) : undefined
        }
      >
        {children}
      </ScrollView>
    </SafeAreaView>
  )
}

const styles = StyleSheet.create({
  fill: { flex: 1 },
  content: { padding: 16, gap: 16 },
})
