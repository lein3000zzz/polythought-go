import { useRouter } from 'expo-router'
import { StyleSheet, View } from 'react-native'

import { perAccount } from '@/api/AccountData'
import { errorMessage } from '@/api/errors'
import {
  useKillSwitchOn,
  useMe,
  usePendingConfirmations,
  useServerVersion,
  useStats,
} from '@/api/queries'
import { IncompatibleServerError } from '@/api/version'
import { useAsk } from '@/components/Ask'
import { Banner } from '@/components/Banner'
import { Button } from '@/components/Button'
import { Card } from '@/components/Card'
import { Freshness } from '@/components/Freshness'
import { Profit } from '@/components/Profit'
import { Row } from '@/components/Row'
import { Screen } from '@/components/Screen'
import { Text } from '@/components/Text'
import { formatDateTime, spokenProfit } from '@/lib/format'
import { useOnline } from '@/offline/online'

/** Home: the kill switch, what the workflows made, and what waits for the user. */
export default perAccount(function HomeScreen() {
  const me = useMe()
  const stats = useStats()
  const held = usePendingConfirmations()
  const version = useServerVersion()

  const refreshing = me.isRefetching || stats.isRefetching || held.isRefetching
  const refresh = () => {
    void me.refetch()
    void stats.refetch()
    void held.refetch()
  }

  return (
    <Screen onRefresh={refresh} refreshing={refreshing}>
      <Freshness queries={[me, stats, held]} />
      {version.error instanceof IncompatibleServerError && (
        <Banner tone="danger" text={version.error.message} />
      )}
      <KillSwitchCard />
      <ProfitCard />
      <WaitingCard />
    </Screen>
  )
})

function KillSwitchCard() {
  const me = useMe()
  const online = useOnline()
  const turnOn = useKillSwitchOn()
  const ask = useAsk()

  const confirm = () =>
    ask({
      title: 'Turn the kill switch on?',
      message:
        'Your workflows stop placing live orders, and their resting live orders are cancelled.',
      choices: [{ label: 'Turn on', destructive: true, onPress: () => turnOn.mutate() }],
    })

  if (!me.data) {
    return (
      <Card title="Kill switch">
        <Text color="mutedForeground">{me.isError ? errorMessage(me.error) : 'Loading…'}</Text>
      </Card>
    )
  }

  const { liveStopped, liveStoppedAt } = me.data
  // Only for as long as it is this one that is on: not once it was turned off and on again.
  const result =
    turnOn.data?.since &&
    liveStoppedAt &&
    Math.abs(Date.parse(turnOn.data.since) - Date.parse(liveStoppedAt)) < 1000
      ? turnOn.data
      : undefined

  return (
    <Card title="Kill switch">
      {liveStopped ? (
        <>
          <Text variant="strong" color="destructive">
            On{liveStoppedAt ? ` since ${formatDateTime(liveStoppedAt)}` : ''}
          </Text>
          <Text color="mutedForeground">
            Your workflows place no live orders. Turn it off in a browser.
          </Text>
          {result && (
            <Text variant="small" color="mutedForeground">
              {result.cancelled} resting {result.cancelled === 1 ? 'order' : 'orders'} cancelled
              {result.left > 0
                ? `, ${result.left} still resting: Polymarket did not cancel them`
                : ''}
              .
            </Text>
          )}
        </>
      ) : (
        <>
          <Text variant="strong">Off: live trading runs</Text>
          <Button
            label="Turn the kill switch on"
            variant="destructive"
            hint="Stops all live orders, after you confirm"
            disabled={!online}
            busy={turnOn.isPending}
            onPress={confirm}
          />
        </>
      )}
      {!online && !liveStopped && (
        <Text variant="small" color="mutedForeground">
          You are offline. This works again once you are back online.
        </Text>
      )}
      {turnOn.isError && <Banner tone="danger" text={errorMessage(turnOn.error)} />}
    </Card>
  )
}

function ProfitCard() {
  const stats = useStats()

  if (!stats.data) {
    return (
      <Card title="Profit">
        <Text color="mutedForeground">
          {stats.isError ? errorMessage(stats.error) : 'Loading…'}
        </Text>
      </Card>
    )
  }

  const { paper, live } = stats.data

  return (
    <Card title="Profit">
      <View style={styles.figures}>
        <Figure label="Paper" text={paper.profit} workflows={paper.workflows} />
        <Figure label="Live" text={live.profit} workflows={live.workflows} />
      </View>
      <Text variant="small" color="mutedForeground">
        What the workflows trading in each mode made since they started, sold and held.
      </Text>
    </Card>
  )
}

function Figure({ label, text, workflows }: { label: string; text: string; workflows: number }) {
  const count = workflows === 1 ? '1 workflow' : `${workflows} workflows`

  return (
    <View
      style={styles.figure}
      accessible
      accessibilityLabel={`${label}: ${spokenProfit(text)}, ${count}`}
    >
      <Text variant="small" color="mutedForeground">
        {label}
      </Text>
      <Profit text={text} />
      <Text variant="small" color="mutedForeground">
        {count}
      </Text>
    </View>
  )
}

function WaitingCard() {
  const router = useRouter()
  const stats = useStats()
  const held = usePendingConfirmations()

  const heldCount = held.data?.length
  const failed = stats.data?.day.failed

  return (
    <Card title="What waits">
      <Row
        title="Held actions"
        detail="Live actions waiting for you to confirm or refuse"
        end={<Count n={heldCount} />}
        label={`Held actions: ${heldCount ?? 'not known yet'}`}
        onPress={() => router.push('/held')}
      />
      <Row
        title="Failed runs"
        detail={
          stats.data
            ? `Of ${stats.data.day.runs} runs in the last 24 hours`
            : 'In the last 24 hours'
        }
        end={<Count n={failed} />}
        label={`Failed runs in the last 24 hours: ${failed ?? 'not known yet'}`}
        onPress={() => router.push('/failures')}
      />
    </Card>
  )
}

// The row's button says the count already.
function Count({ n }: { n: number | undefined }) {
  return (
    <Text
      variant="heading"
      color={n ? 'destructive' : 'mutedForeground'}
      accessibilityRole="none"
      importantForAccessibility="no"
    >
      {n === undefined ? '…' : String(n)}
    </Text>
  )
}

const styles = StyleSheet.create({
  figures: { flexDirection: 'row', flexWrap: 'wrap', gap: 16 },
  figure: { flexGrow: 1, flexBasis: 140, gap: 2 },
})
