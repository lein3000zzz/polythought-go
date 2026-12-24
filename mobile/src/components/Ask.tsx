import { createContext, use, useEffect, useState, type ReactNode } from 'react'
import { BackHandler, ScrollView, StyleSheet, View } from 'react-native'
import { SafeAreaView } from 'react-native-safe-area-context'

import { Button } from './Button'
import { Card } from './Card'
import { Text } from './Text'

export type Question = {
  title: string
  message: string
  /** What the user can choose; Cancel is always there after them, and does nothing. */
  choices: { label: string; destructive?: boolean; onPress(): void }[]
}

const AskContext = createContext<((q: Question) => void) | null>(null)

/**
 * Asks the user to confirm, over the page. React Native's Alert is a window of its own,
 * which Android would keep above the app lock with its buttons working: this is drawn
 * inside the app, so the lock covers it as it covers the rest.
 */
export function AskProvider({ children }: { children: ReactNode }) {
  const [question, setQuestion] = useState<Question | null>(null)

  useEffect(() => {
    if (!question) return

    const sub = BackHandler.addEventListener('hardwareBackPress', () => {
      setQuestion(null)
      return true
    })
    return () => sub.remove()
  }, [question])

  const choose = (onPress?: () => void) => {
    setQuestion(null)
    onPress?.()
  }

  return (
    <AskContext value={setQuestion}>
      <View
        style={styles.fill}
        importantForAccessibility={question ? 'no-hide-descendants' : 'auto'}
        accessibilityElementsHidden={question !== null}
      >
        {children}
      </View>
      {question && (
        <SafeAreaView style={[StyleSheet.absoluteFill, styles.backdrop]}>
          <ScrollView contentContainerStyle={styles.centre}>
            <Card title={question.title} accessibilityLiveRegion="polite">
              <Text color="mutedForeground">{question.message}</Text>
              {question.choices.map((c) => (
                <Button
                  key={c.label}
                  label={c.label}
                  variant={c.destructive ? 'destructive' : 'secondary'}
                  onPress={() => choose(c.onPress)}
                />
              ))}
              <Button label="Cancel" variant="ghost" onPress={() => choose()} />
            </Card>
          </ScrollView>
        </SafeAreaView>
      )}
    </AskContext>
  )
}

/** Shows a question over the page. */
export function useAsk(): (q: Question) => void {
  const ask = use(AskContext)
  if (!ask) throw new Error('useAsk is used outside AskProvider')
  return ask
}

const styles = StyleSheet.create({
  fill: { flex: 1 },
  backdrop: { backgroundColor: 'rgba(0, 0, 0, 0.6)' },
  centre: { flexGrow: 1, justifyContent: 'center', padding: 24 },
})
