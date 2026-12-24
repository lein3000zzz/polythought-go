import { formatProfit, spokenProfit } from '@/lib/format'

import { Text } from './Text'

/** +$12.40 in green, −$1.20 in red; said as "up" or "down" too, not by colour alone. */
export function Profit({
  text,
  variant = 'figure',
}: {
  text: string
  variant?: 'figure' | 'body'
}) {
  const n = Number(text)

  return (
    <Text
      variant={variant}
      color={n > 0 ? 'positive' : n < 0 ? 'destructive' : 'foreground'}
      accessibilityLabel={spokenProfit(text)}
    >
      {formatProfit(text)}
    </Text>
  )
}
