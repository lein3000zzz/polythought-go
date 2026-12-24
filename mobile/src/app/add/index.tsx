import { useRouter } from 'expo-router'
import { useState } from 'react'

import { parseServerAddress } from '@/accounts/server'
import { Button } from '@/components/Button'
import { Card } from '@/components/Card'
import { Field } from '@/components/Field'
import { Screen } from '@/components/Screen'
import { Text } from '@/components/Text'

/** Adding an account, first step: which server, typed or from the QR code. */
export default function AddAccountScreen() {
  const router = useRouter()
  const [address, setAddress] = useState('')
  const [error, setError] = useState<string>()

  const next = () => {
    const parsed = parseServerAddress(address)
    if (!parsed.ok) {
      setError(parsed.error)
      return
    }

    setError(undefined)
    router.push({ pathname: '/add/sign-in', params: { server: parsed.value.origin } })
  }

  return (
    <Screen>
      <Text variant="title">Add an account</Text>
      <Text color="mutedForeground">
        Sign this phone in to a Polythought server. The editor stays on the web: here you watch your
        workflows and step in when you need to.
      </Text>

      <Card title="Scan a QR code">
        <Text color="mutedForeground">
          In a browser, open Settings, Devices and choose to connect a phone. Scanning the code it
          shows signs this phone in, with no password.
        </Text>
        <Button label="Scan the QR code" onPress={() => router.push('/add/scan')} />
      </Card>

      <Card title="Or type the address">
        <Field
          label="Server address"
          placeholder="polythought.example.com"
          value={address}
          onChangeText={(t) => {
            setAddress(t)
            setError(undefined)
          }}
          error={error}
          autoCapitalize="none"
          autoCorrect={false}
          autoComplete="url"
          keyboardType="url"
          returnKeyType="next"
          onSubmitEditing={next}
        />
        <Button label="Continue" variant="secondary" onPress={next} disabled={!address.trim()} />
      </Card>
    </Screen>
  )
}
