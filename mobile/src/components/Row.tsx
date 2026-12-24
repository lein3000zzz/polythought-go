import type { ReactNode } from 'react'
import { Pressable, StyleSheet, View } from 'react-native'

import { useColors } from '@/theme/colors'

import { Text } from './Text'

type Props = {
  title: string
  detail?: string
  /**
   * What sits at the end of the row, such as a switch: a control of its own, apart from
   * the row's button, so a screen reader reaches each.
   */
  end?: ReactNode
  onPress?: () => void
  /** What a screen reader says for the row's button, when the text does not say it all. */
  label?: string
  hint?: string
  selected?: boolean
  /** One of a choice of several, as in a radio group. */
  radio?: boolean
}

/** A line of a list, pressable when it leads somewhere; it wraps its text as it grows. */
export function Row({ title, detail, end, onPress, label, hint, selected, radio }: Props) {
  const colors = useColors()

  const text = (
    <>
      <Text variant="strong">{title}</Text>
      {detail ? (
        <Text variant="small" color="mutedForeground">
          {detail}
        </Text>
      ) : null}
    </>
  )

  return (
    <View style={styles.row}>
      {onPress ? (
        <Pressable
          accessibilityRole={radio ? 'radio' : 'button'}
          accessibilityLabel={label ?? (detail ? `${title}. ${detail}` : title)}
          accessibilityHint={hint}
          accessibilityState={
            selected === undefined ? undefined : radio ? { checked: selected } : { selected }
          }
          onPress={onPress}
          style={({ pressed }) => [
            styles.text,
            { backgroundColor: pressed ? colors.muted : 'transparent' },
          ]}
        >
          {text}
        </Pressable>
      ) : (
        <View style={styles.text}>{text}</View>
      )}
      {end}
    </View>
  )
}

const styles = StyleSheet.create({
  row: { flexDirection: 'row', alignItems: 'center', gap: 12 },
  text: { flex: 1, gap: 2, minHeight: 48, paddingVertical: 8, justifyContent: 'center' },
})
