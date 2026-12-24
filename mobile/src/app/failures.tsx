import { Card } from '@/components/Card'
import { Screen } from '@/components/Screen'
import { Text } from '@/components/Text'

/** Failed runs: listed here in a later version. */
export default function FailuresScreen() {
  return (
    <Screen>
      <Card title="Failed runs">
        <Text>
          A list of the runs that failed comes in a later version of the app. Each workflow’s
          page shows its recent runs, the failed ones with what went wrong.
        </Text>
      </Card>
    </Screen>
  )
}
