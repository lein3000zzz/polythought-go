import { useColorScheme } from 'react-native'

/**
 * The web app's colours (web/src/index.css), in hex as React Native takes them: its
 * neutral greys, red for what is destructive and for losses, green for gains, and amber
 * for warnings. Text on its background passes WCAG AA in both themes (colors.test.ts).
 */
export type Colors = {
  background: string
  foreground: string
  card: string
  border: string
  muted: string
  mutedForeground: string
  primary: string
  primaryForeground: string
  secondary: string
  secondaryForeground: string
  destructive: string
  destructiveForeground: string
  positive: string
  warning: string
  warningForeground: string
  ring: string
}

export const light: Colors = {
  background: '#ffffff',
  foreground: '#0a0a0a',
  card: '#ffffff',
  border: '#e5e5e5',
  muted: '#f5f5f5',
  mutedForeground: '#737373',
  primary: '#171717',
  primaryForeground: '#fafafa',
  secondary: '#f5f5f5',
  secondaryForeground: '#171717',
  destructive: '#e7000b',
  destructiveForeground: '#ffffff',
  // The web's emerald-600 reads too light for small text on white: emerald-700.
  positive: '#007a55',
  warning: '#fef3c6',
  warningForeground: '#7b3306',
  // The web draws its ring at half strength, as a glow: a phone's focus outline needs 3:1.
  ring: '#737373',
}

export const dark: Colors = {
  background: '#0a0a0a',
  foreground: '#fafafa',
  card: '#171717',
  border: '#2e2e2e',
  muted: '#262626',
  mutedForeground: '#a1a1a1',
  primary: '#e5e5e5',
  primaryForeground: '#171717',
  secondary: '#262626',
  secondaryForeground: '#fafafa',
  destructive: '#ff6467',
  destructiveForeground: '#0a0a0a',
  positive: '#00d492',
  warning: '#461901',
  warningForeground: '#fee685',
  ring: '#737373',
}

/** The colours of the system's theme, light or dark. */
export function useColors(): Colors {
  return useColorScheme() === 'dark' ? dark : light
}

/** Geist, linked into the app by expo-font (app.config.ts), at the weights it has. */
export const font = {
  regular: { fontFamily: 'Geist', fontWeight: '400' },
  medium: { fontFamily: 'Geist', fontWeight: '500' },
  semibold: { fontFamily: 'Geist', fontWeight: '600' },
  bold: { fontFamily: 'Geist', fontWeight: '700' },
} as const
