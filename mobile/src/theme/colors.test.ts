import { dark, light, type Colors } from './colors'

// WCAG 2's relative luminance and contrast ratio.
function luminance(hex: string): number {
  const [r, g, b] = [1, 3, 5].map((i) => {
    const c = parseInt(hex.slice(i, i + 2), 16) / 255
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  }) as [number, number, number]

  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x) as [number, number]
  return (hi + 0.05) / (lo + 0.05)
}

// The text colours the app draws, on what it draws them on.
const pairs: [keyof Colors, keyof Colors][] = [
  ['foreground', 'background'],
  ['foreground', 'card'],
  ['foreground', 'muted'],
  ['mutedForeground', 'background'],
  ['mutedForeground', 'card'],
  ['primaryForeground', 'primary'],
  ['secondaryForeground', 'secondary'],
  ['destructive', 'background'],
  ['destructive', 'card'],
  ['destructiveForeground', 'destructive'],
  ['positive', 'background'],
  ['positive', 'card'],
  ['warningForeground', 'warning'],
]

describe.each([
  ['light', light],
  ['dark', dark],
])('the %s theme', (_, colors) => {
  it.each(pairs)('draws %s on %s with AA contrast for small text', (text, on) => {
    expect(contrast(colors[text], colors[on])).toBeGreaterThanOrEqual(4.5)
  })

  it('outlines controls with at least 3:1 against the page, as focus rings need', () => {
    expect(contrast(colors.ring, colors.background)).toBeGreaterThanOrEqual(3)
  })
})
