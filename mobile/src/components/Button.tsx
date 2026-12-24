import { ActivityIndicator, Pressable, StyleSheet, View } from 'react-native'

import { useColors, type Colors } from '@/theme/colors'

import { Text } from './Text'

type Variant = 'primary' | 'secondary' | 'destructive' | 'ghost'

type Props = {
  label: string
  onPress(): void
  variant?: Variant
  disabled?: boolean
  busy?: boolean
  /** What happens, for a screen reader, when the label does not say it all. */
  hint?: string
}

const looks: Record<Variant, { bg: keyof Colors; fg: keyof Colors; border?: keyof Colors }> = {
  primary: { bg: 'primary', fg: 'primaryForeground' },
  secondary: { bg: 'secondary', fg: 'secondaryForeground', border: 'border' },
  destructive: { bg: 'destructive', fg: 'destructiveForeground' },
  ghost: { bg: 'background', fg: 'foreground' },
}

/** A button at least 48 dp tall, as Android's touch targets are, that grows with its text. */
export function Button({
  label,
  onPress,
  variant = 'primary',
  disabled = false,
  busy = false,
  hint,
}: Props) {
  const colors = useColors()
  const look = looks[variant]
  const off = disabled || busy

  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={label}
      accessibilityHint={hint}
      accessibilityState={{ disabled: off, busy }}
      disabled={off}
      onPress={onPress}
      style={({ pressed }) => [
        styles.button,
        {
          backgroundColor: colors[look.bg],
          borderColor: look.border ? colors[look.border] : colors[look.bg],
          opacity: off ? 0.5 : pressed ? 0.8 : 1,
        },
      ]}
    >
      <View style={styles.content}>
        {busy && <ActivityIndicator color={colors[look.fg]} />}
        <Text variant="strong" color={look.fg} style={styles.label}>
          {label}
        </Text>
      </View>
    </Pressable>
  )
}

const styles = StyleSheet.create({
  button: {
    minHeight: 48,
    borderRadius: 10,
    borderWidth: 1,
    paddingHorizontal: 16,
    paddingVertical: 10,
    justifyContent: 'center',
  },
  content: { flexDirection: 'row', alignItems: 'center', justifyContent: 'center', gap: 8 },
  label: { textAlign: 'center', flexShrink: 1 },
})
