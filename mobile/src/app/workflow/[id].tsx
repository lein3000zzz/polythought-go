import { Stack, useLocalSearchParams } from 'expo-router'
import { StyleSheet, View } from 'react-native'

import { perAccount } from '@/api/AccountData'
import type { Schemas } from '@/api/client'
import { errorMessage } from '@/api/errors'
import { useExecutions, useOrders, useTrading, useWorkflowStats } from '@/api/queries'
import { Banner } from '@/components/Banner'
import { Button } from '@/components/Button'
import { Card } from '@/components/Card'
import { Freshness } from '@/components/Freshness'
import { Profit } from '@/components/Profit'
import { Row } from '@/components/Row'
import { Screen } from '@/components/Screen'
import { Text } from '@/components/Text'
import { lastRunLabel, modeLabel, runStatusLabels } from '@/features/labels'
import { orderText, resultText } from '@/features/orderText'
import { useSwitchOffFlow } from '@/features/useSwitchOffFlow'
import { formatDateTime, formatDollars, formatDuration, spokenProfit } from '@/lib/format'
import { useNow } from '@/lib/useNow'
import { useOnline } from '@/offline/online'

/** A workflow: whether it is on, what it made, its recent runs and orders. Read-only, but for switching it off. */
export default perAccount(function WorkflowScreen() {
  const { id } = useLocalSearchParams<{ id: string }>()
  const stats = useWorkflowStats(id)
  const trading = useTrading(id)
  const runs = useExecutions(id)
  const orders = useOrders(id)
  const online = useOnline()
  const switchOff = useSwitchOffFlow()
  const w = stats.data
  const now = useNow()

  const refresh = () => {
    void stats.refetch()
    void trading.refetch()
    void runs.refetch()
    void orders.refetch()
  }

  return (
    <Screen
      onRefresh={refresh}
      refreshing={stats.isRefetching || runs.isRefetching || orders.isRefetching}
    >
      <Stack.Screen options={{ title: w?.name ?? 'Workflow' }} />
      <Freshness queries={[stats, trading, runs, orders]} />

      <Card>
        {w ? (
          <>
            <Text variant="title">{w.name}</Text>
            <Text>
              {w.active ? 'On' : 'Off'}. {modeLabel(w)}.
            </Text>
            <Text color="mutedForeground">{lastRunLabel(w, now)}.</Text>
            {w.active ? (
              <Button
                label="Switch off"
                variant="secondary"
                hint="Stops it running, after you confirm"
                disabled={!online}
                busy={switchOff.busyWith === w.id}
                onPress={() => switchOff.start(w.id, w.name)}
              />
            ) : (
              <Text variant="small" color="mutedForeground">
                Switch it on in a browser for now.
              </Text>
            )}
            {switchOff.error && <Banner tone="danger" text={switchOff.error} />}
            {switchOff.notice && <Banner tone="warning" text={switchOff.notice} />}
          </>
        ) : (
          <Text color="mutedForeground">
            {stats.isError
              ? errorMessage(stats.error)
              : stats.isPending
                ? 'Loading…'
                : 'This workflow is gone.'}
          </Text>
        )}
      </Card>

      <Card title="Profit">
        {trading.data ? (
          <TradingFigures account={trading.data.account} />
        ) : (
          <Text color="mutedForeground">
            {trading.isError ? errorMessage(trading.error) : 'Loading…'}
          </Text>
        )}
      </Card>

      <Card title="Recent runs">
        {runs.data ? (
          runs.data.executions.length === 0 ? (
            <Text color="mutedForeground">No runs yet.</Text>
          ) : (
            runs.data.executions.map((e) => <RunRow key={e.id} run={e} />)
          )
        ) : (
          <Text color="mutedForeground">
            {runs.isError ? errorMessage(runs.error) : 'Loading…'}
          </Text>
        )}
      </Card>

      <Card title="Recent orders">
        {orders.data ? (
          orders.data.orders.length === 0 ? (
            <Text color="mutedForeground">No orders yet.</Text>
          ) : (
            orders.data.orders.map((o) => <OrderRow key={o.id} order={o} />)
          )
        ) : (
          <Text color="mutedForeground">
            {orders.isError ? errorMessage(orders.error) : 'Loading…'}
          </Text>
        )}
      </Card>
    </Screen>
  )
})

function TradingFigures({ account: a }: { account: Schemas['AccountSummary'] }) {
  const mode = a.mode === 'live' ? 'Live' : 'Paper'

  return (
    <View style={styles.figures}>
      <View
        style={styles.figure}
        accessible
        accessibilityLabel={`${mode} profit: ${spokenProfit(a.profit)}`}
      >
        <Text variant="small" color="mutedForeground">
          {mode} profit
        </Text>
        <Profit text={a.profit} />
      </View>
      <View
        style={styles.figure}
        accessible
        accessibilityLabel={
          a.cashKnown ? `Worth ${formatDollars(a.worth)}` : 'Worth: not known just now'
        }
      >
        <Text variant="small" color="mutedForeground">
          Worth
        </Text>
        <Text variant="figure">{a.cashKnown ? formatDollars(a.worth) : '–'}</Text>
      </View>
      {!a.cashKnown && (
        <Text variant="small" color="mutedForeground">
          Its wallet’s cash could not be read just now.
        </Text>
      )}
      {a.mode === 'paper' && !a.open && (
        <Text variant="small" color="mutedForeground">
          Its paper account opens with its first order.
        </Text>
      )}
    </View>
  )
}

function RunRow({ run }: { run: Schemas['Execution'] }) {
  const detail = [formatDateTime(run.startedAt)]
  // One still going has no length yet.
  if (run.status !== 'running' && run.status !== 'waiting') {
    detail.push(formatDuration(run.durationMs))
  }
  if (run.test) detail.push('a test run')

  return (
    <View>
      <Row title={runStatusLabels[run.status]} detail={detail.join(', ')} />
      {run.error ? (
        <Text variant="small" color="destructive">
          {run.error}
        </Text>
      ) : null}
    </View>
  )
}

function OrderRow({ order: o }: { order: Schemas['Order'] }) {
  const mode = o.mode === 'live' ? 'Live' : 'Paper'
  return <Row title={orderText(o)} detail={`${resultText(o)}. ${mode}, ${formatDateTime(o.at)}`} />
}

const styles = StyleSheet.create({
  figures: { flexDirection: 'row', flexWrap: 'wrap', gap: 16 },
  figure: { flexGrow: 1, flexBasis: 140, gap: 2 },
})
