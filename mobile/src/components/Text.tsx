import { Text as RNText, type TextProps } from 'react-native'

import { font, useColors, type Colors } from '@/theme/colors'

const variants = {
  title: { ...font.semibold, fontSize: 24, lineHeight: 30 },
  heading: { ...font.semibold, fontSize: 18, lineHeight: 24 },
  body: { ...font.regular, fontSize: 16, lineHeight: 22 },
  strong: { ...font.medium, fontSize: 16, lineHeight: 22 },
  small: { ...font.regular, fontSize: 14, lineHeight: 20 },
  figure: { ...font.semibold, fontSize: 22, lineHeight: 28, fontVariant: ['tabular-nums'] },
} as const

type Props = TextProps & {
  variant?: keyof typeof variants
  color?: keyof Colors
}

/**
 * Text in Geist, in the theme's colours. It grows with the phone's font size, as all
 * text in the app does: layouts wrap rather than cut it.
 */
export function Text({ variant = 'body', color = 'foreground', style, ...props }: Props) {
  const colors = useColors()
  const heading = variant === 'title' || variant === 'heading'

  return (
    <RNText
      accessibilityRole={heading ? 'header' : undefined}
      {...props}
      style={[variants[variant], { color: colors[color] }, style]}
    />
  )
}
