import { useLocalSearchParams, useRouter } from 'expo-router'
import { useEffect, useState } from 'react'
import { Pressable, StyleSheet, View } from 'react-native'

import { groupCode, httpWarning, parsePairingCode, parseServerAddress } from '@/accounts/server'
import { useSignIn } from '@/accounts/useSignIn'
import { errorMessage } from '@/api/errors'
import { checkServer, type ServerVersion } from '@/api/version'
import { Banner } from '@/components/Banner'
import { Button } from '@/components/Button'
import { Card } from '@/components/Card'
import { Field } from '@/components/Field'
import { Screen } from '@/components/Screen'
import { Text } from '@/components/Text'
import { useOnline } from '@/offline/online'
import { useColors } from '@/theme/colors'

type Method = 'password' | 'code'

type Check =
  | { state: 'checking' }
  | { state: 'ok'; version: ServerVersion }
  | { state: 'refused'; message: string }

/**
 * Adding an account, second step: the server is checked to work with this app, then the
 * phone signs in by email and password, or by a pairing code from the browser.
 */
export default function SignInScreen() {
  const params = useLocalSearchParams<{ server?: string; code?: string; replaces?: string }>()
  const router = useRouter()
  const online = useOnline()
  const signIn = useSignIn()

  // The parameters may come from a link: they are read again, as strictly as typed.
  const parsed = parseServerAddress(params.server ?? '')
  const server = parsed.ok ? parsed.value : undefined
  const origin = server?.origin

  const [check, setCheck] = useState<Check>({ state: 'checking' })
  const [method, setMethod] = useState<Method>(params.code ? 'code' : 'password')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [code, setCode] = useState(params.code ? groupCode(params.code) : '')
  const [codeError, setCodeError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    if (!origin) return

    let live = true
    checkServer(origin)
      .then((version) => live && setCheck({ state: 'ok', version }))
      .catch((e: unknown) => {
        if (!live) return
        setCheck({ state: 'refused', message: errorMessage(e) })
      })

    return () => {
      live = false
    }
  }, [origin, attempt])

  if (!parsed.ok || !server) {
    return (
      <Screen>
        <Banner tone="danger" text={parsed.ok ? 'That is not a server address.' : parsed.error} />
        <Button label="Type an address" onPress={() => router.replace('/add')} />
      </Screen>
    )
  }

  const filled = method === 'password' ? email.trim() !== '' && password !== '' : code.trim() !== ''

  const ready = filled && check.state === 'ok' && online && !busy

  // From the button or the keyboard, only once the server is checked.
  const submit = async () => {
    if (!ready) return

    let credentials
    if (method === 'password') {
      credentials = { kind: 'password' as const, email, password }
    } else {
      const c = parsePairingCode(code)
      if (!c.ok) {
        setCodeError(c.error)
        return
      }
      credentials = { kind: 'code' as const, code: c.value }
    }

    setBusy(true)
    setError(undefined)
    try {
      await signIn(server, credentials, params.replaces)
      if (router.canDismiss()) router.dismissAll()
      router.replace('/')
    } catch (e) {
      setError(errorMessage(e))
      setBusy(false)
    }
  }

  return (
    <Screen>
      <Card>
        <Text variant="heading">{server.host}</Text>
        {check.state === 'checking' && <Text color="mutedForeground">Checking the server…</Text>}
        {check.state === 'ok' && (
          <Text color="mutedForeground">
            Polythought{' '}
            {check.version.version === 'dev' ? 'development build' : check.version.version}
          </Text>
        )}
        {check.state === 'refused' && (
          <>
            <Banner tone="danger" text={check.message} />
            <Button
              label="Check again"
              variant="secondary"
              onPress={() => {
                setCheck({ state: 'checking' })
                setAttempt((n) => n + 1)
              }}
            />
          </>
        )}
        {server.insecure && <Banner tone="warning" text={httpWarning} />}
      </Card>

      <MethodTabs method={method} onChange={setMethod} />

      <Card>
        {method === 'password' ? (
          <>
            <Field
              label="Email"
              value={email}
              onChangeText={setEmail}
              autoCapitalize="none"
              autoComplete="email"
              keyboardType="email-address"
              textContentType="emailAddress"
            />
            <Field
              label="Password"
              value={password}
              onChangeText={setPassword}
              secureTextEntry
              autoComplete="current-password"
              textContentType="password"
              onSubmitEditing={() => void submit()}
            />
          </>
        ) : (
          <Field
            label="Pairing code"
            note="From Settings, Devices in a browser: 12 letters and digits."
            placeholder="ABCD-EFGH-JKMN"
            value={code}
            onChangeText={(t) => {
              setCode(t)
              setCodeError(undefined)
            }}
            error={codeError}
            autoCapitalize="characters"
            autoCorrect={false}
            onSubmitEditing={() => void submit()}
          />
        )}

        {error && <Banner tone="danger" text={error} />}

        <Button label="Sign in" busy={busy} disabled={!ready} onPress={() => void submit()} />
        <Text variant="small" color="mutedForeground">
          Signing in makes a key for this account that only your fingerprint, face or screen lock
          unlocks, for the actions that need you to confirm them on this phone.
        </Text>
        {!online && (
          <Text variant="small" color="mutedForeground">
            You are offline. Connect to sign in.
          </Text>
        )}
      </Card>
    </Screen>
  )
}

function MethodTabs({ method, onChange }: { method: Method; onChange(m: Method): void }) {
  const colors = useColors()
  const tabs: [Method, string][] = [
    ['password', 'Email and password'],
    ['code', 'Pairing code'],
  ]

  return (
    <View accessibilityRole="tablist" style={[styles.tabs, { backgroundColor: colors.muted }]}>
      {tabs.map(([m, label]) => {
        const selected = m === method
        return (
          <Pressable
            key={m}
            accessibilityRole="tab"
            accessibilityLabel={label}
            accessibilityState={{ selected }}
            onPress={() => onChange(m)}
            style={[styles.tab, selected && { backgroundColor: colors.background }]}
          >
            <Text variant="strong" color={selected ? 'foreground' : 'mutedForeground'}>
              {label}
            </Text>
          </Pressable>
        )
      })}
    </View>
  )
}

const styles = StyleSheet.create({
  tabs: { flexDirection: 'row', flexWrap: 'wrap', borderRadius: 10, padding: 4, gap: 4 },
  tab: {
    flexGrow: 1,
    flexBasis: 140,
    minHeight: 48,
    borderRadius: 8,
    alignItems: 'center',
    justifyContent: 'center',
    paddingHorizontal: 8,
  },
})
