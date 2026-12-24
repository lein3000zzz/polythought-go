import { StyleSheet, View } from 'react-native'

import { useColors, type Colors } from '@/theme/colors'

import { Text } from './Text'

type Tone = 'info' | 'warning' | 'danger'

const tones: Record<Tone, { bg: keyof Colors; fg: keyof Colors }> = {
  info: { bg: 'muted', fg: 'foreground' },
  warning: { bg: 'warning', fg: 'warningForeground' },
  danger: { bg: 'muted', fg: 'destructive' },
}

/** A short notice in a band, which a screen reader reads as it appears. */
export function Banner({ text, tone = 'info' }: { text: string; tone?: Tone }) {
  const colors = useColors()
  const t = tones[tone]

  return (
    <View
      accessibilityRole={tone === 'info' ? 'text' : 'alert'}
      accessibilityLiveRegion="polite"
      style={[styles.banner, { backgroundColor: colors[t.bg] }]}
    >
      <Text variant="small" color={t.fg}>
        {text}
      </Text>
    </View>
  )
}

const styles = StyleSheet.create({
  banner: { borderRadius: 10, paddingHorizontal: 12, paddingVertical: 10 },
})
