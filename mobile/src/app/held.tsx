import { Card } from '@/components/Card'
import { Screen } from '@/components/Screen'
import { Text } from '@/components/Text'

/** Held actions: listed and decided here in a later version. */
export default function HeldScreen() {
  return (
    <Screen>
      <Card title="Held actions">
        <Text>
          Seeing and deciding held actions on this phone comes in a later version of the app. Decide
          them in a browser at Settings, Confirmations for now.
        </Text>
      </Card>
    </Screen>
  )
}
