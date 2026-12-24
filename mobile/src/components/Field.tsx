import { useState } from 'react'
import { StyleSheet, TextInput, View, type TextInputProps } from 'react-native'

import { font, useColors } from '@/theme/colors'

import { Text } from './Text'

type Props = Omit<TextInputProps, 'style'> & {
  label: string
  error?: string
  note?: string
}

/** A labelled text field: the label is what a screen reader says for it. */
export function Field({ label, error, note, ...props }: Props) {
  const colors = useColors()
  const [focused, setFocused] = useState(false)

  return (
    <View style={styles.field}>
      <Text variant="small" color="mutedForeground">
        {label}
      </Text>
      <TextInput
        accessibilityLabel={label}
        accessibilityHint={error ?? note}
        placeholderTextColor={colors.mutedForeground}
        selectionColor={colors.ring}
        {...props}
        onFocus={(e) => {
          setFocused(true)
          props.onFocus?.(e)
        }}
        onBlur={(e) => {
          setFocused(false)
          props.onBlur?.(e)
        }}
        style={[
          styles.input,
          font.regular,
          {
            color: colors.foreground,
            backgroundColor: colors.background,
            borderColor: error ? colors.destructive : focused ? colors.ring : colors.border,
          },
        ]}
      />
      {error ? (
        <Text variant="small" color="destructive" accessibilityLiveRegion="polite">
          {error}
        </Text>
      ) : note ? (
        <Text variant="small" color="mutedForeground">
          {note}
        </Text>
      ) : null}
    </View>
  )
}

const styles = StyleSheet.create({
  field: { gap: 6 },
  input: {
    minHeight: 48,
    borderWidth: 1,
    borderRadius: 10,
    paddingHorizontal: 12,
    paddingVertical: 10,
    fontSize: 16,
  },
})
