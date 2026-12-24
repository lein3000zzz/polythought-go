import type { ReactNode } from 'react'
import { StyleSheet, View, type ViewProps } from 'react-native'

import { useColors } from '@/theme/colors'

import { Text } from './Text'

type Props = ViewProps & { title?: string; children: ReactNode }

/** A bordered group, as the web's cards are, with an optional heading. */
export function Card({ title, children, style, ...props }: Props) {
  const colors = useColors()

  return (
    <View
      {...props}
      style={[styles.card, { backgroundColor: colors.card, borderColor: colors.border }, style]}
    >
      {title !== undefined && <Text variant="heading">{title}</Text>}
      {children}
    </View>
  )
}

const styles = StyleSheet.create({
  card: { borderWidth: 1, borderRadius: 12, padding: 16, gap: 12 },
})
