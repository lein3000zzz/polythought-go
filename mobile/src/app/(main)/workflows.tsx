import { useRouter } from 'expo-router'
import { StyleSheet, Switch, View } from 'react-native'

import { perAccount } from '@/api/AccountData'
import type { Schemas } from '@/api/client'
import { errorMessage } from '@/api/errors'
import { useStats } from '@/api/queries'
import { Banner } from '@/components/Banner'
import { Card } from '@/components/Card'
import { Freshness } from '@/components/Freshness'
import { Row } from '@/components/Row'
import { Screen } from '@/components/Screen'
import { Text } from '@/components/Text'
import { workflowSummary } from '@/features/labels'
import { useSwitchOffFlow } from '@/features/useSwitchOffFlow'
import { useNow } from '@/lib/useNow'
import { useOnline } from '@/offline/online'
import { useColors } from '@/theme/colors'

/** On first, then by name. */
function ordered(list: Schemas['WorkflowStats'][]) {
  return [...list].sort((a, b) =>
    a.active === b.active ? a.name.localeCompare(b.name) : a.active ? -1 : 1,
  )
}

/** The workflows: whether each is on, its mode and its last run, with a switch to turn one off. */
export default perAccount(function WorkflowsScreen() {
  const stats = useStats()
  const router = useRouter()
  const online = useOnline()
  const colors = useColors()
  const switchOff = useSwitchOffFlow()
  const now = useNow()

  const list = stats.data ? ordered(stats.data.workflows) : undefined

  return (
    <Screen onRefresh={() => void stats.refetch()} refreshing={stats.isRefetching}>
      <Freshness queries={[stats]} />
      {switchOff.error && <Banner tone="danger" text={switchOff.error} />}
      {switchOff.notice && <Banner tone="warning" text={switchOff.notice} />}

      {!list ? (
        <Text color="mutedForeground">
          {stats.isError ? errorMessage(stats.error) : 'Loading…'}
        </Text>
      ) : list.length === 0 ? (
        <Card>
          <Text color="mutedForeground">
            No workflows yet. Make one in a browser: the editor is on the web.
          </Text>
        </Card>
      ) : (
        <Card>
          {list.map((w, i) => (
            <View key={w.id}>
              {i > 0 && <View style={[styles.rule, { backgroundColor: colors.border }]} />}
              <Row
                title={w.name}
                detail={workflowSummary(w, now)}
                hint="Opens its runs, profit and orders"
                onPress={() => router.push({ pathname: '/workflow/[id]', params: { id: w.id } })}
                end={
                  <Switch
                    value={w.active}
                    disabled={!w.active || !online || switchOff.busyWith === w.id}
                    onValueChange={(on) => {
                      if (!on) switchOff.start(w.id, w.name)
                    }}
                    accessibilityLabel={`${w.name} is ${w.active ? 'on' : 'off'}`}
                    accessibilityHint={
                      w.active
                        ? online
                          ? 'Switches it off, after you confirm'
                          : 'You are offline'
                        : 'Switch it on in a browser'
                    }
                    trackColor={{ true: colors.primary, false: colors.muted }}
                    thumbColor={w.active ? colors.primaryForeground : colors.mutedForeground}
                  />
                }
              />
            </View>
          ))}
        </Card>
      )}

      {list && list.some((w) => !w.active) && (
        <Text variant="small" color="mutedForeground">
          Switching a workflow on needs your fingerprint or screen lock, which comes in a later
          version of the app. Do it in a browser for now.
        </Text>
      )}
    </Screen>
  )
})

const styles = StyleSheet.create({
  rule: { height: StyleSheet.hairlineWidth },
})
