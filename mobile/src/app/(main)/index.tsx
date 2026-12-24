import { useRouter } from 'expo-router'
import { StyleSheet, View } from 'react-native'

import { perAccount } from '@/api/AccountData'
import type { Schemas } from '@/api/client'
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
import { UpdateNotice } from '@/components/UpdateNotice'
import { otherMidnight, todayIn, type Today } from '@/features/today'
import { formatDateTime, spokenProfit } from '@/lib/format'
import { useNow } from '@/lib/useNow'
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
      <UpdateNotice dismissible />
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
        'Your workflows stop placing live orders, and the server cancels those resting, one at a ' +
        'time.',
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
  const now = useNow()

  if (!stats.data) {
    return (
      <Card title="Profit">
        <Text color="mutedForeground">
          {stats.isError ? errorMessage(stats.error) : 'Loading…'}
        </Text>
      </Card>
    )
  }

  const midnight = otherMidnight(stats.data)

  return (
    <Card title="Profit">
      <View style={styles.figures}>
        <Figure label="Paper" totals={stats.data.paper} today={todayIn(stats.data, 'paper', now)} />
        <Figure label="Live" totals={stats.data.live} today={todayIn(stats.data, 'live', now)} />
      </View>
      <Text variant="small" color="mutedForeground">
        What the workflows trading in each mode made, sold and held.{midnight && ` ${midnight}`}
      </Text>
    </Card>
  )
}

function Figure({
  label,
  totals,
  today,
}: {
  label: string
  totals: Schemas['StatsTotals']
  today: Today
}) {
  const count = totals.workflows === 1 ? '1 workflow' : `${totals.workflows} workflows`
  const spoken = today.known
    ? `${spokenProfit(today.profit)} today`
    : `today not known. ${today.why}`

  return (
    <View
      style={styles.figure}
      accessible
      accessibilityLabel={`${label}: ${spoken}. Since the start: ${spokenProfit(totals.profit)}, ${count}`}
    >
      <Text variant="small" color="mutedForeground">
        {label} today
      </Text>
      {today.known ? (
        <Profit text={today.profit} />
      ) : (
        <>
          <Text variant="strong">Not known</Text>
          <Text variant="small" color="mutedForeground">
            {today.why}
          </Text>
        </>
      )}
      <Text variant="small" color="mutedForeground">
        Since the start
      </Text>
      <Profit text={totals.profit} variant="body" />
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
