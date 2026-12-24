import { render, screen, userEvent } from '@testing-library/react-native'
import { useEffect } from 'react'
import { SafeAreaProvider } from 'react-native-safe-area-context'

import { AskProvider, useAsk, type Question } from './Ask'

const act = jest.fn()
const question: Question = {
  title: 'Sign out of A?',
  message: 'From A.',
  choices: [{ label: 'Sign out', onPress: act }],
}

const seen: { ask?: (q: Question) => void } = {}
function Page() {
  const ask = useAsk()
  useEffect(() => {
    seen.ask = ask
  }, [ask])
  return null
}
const ask = (q: Question) => seen.ask!(q)

const app = (accountId: string) => (
  <SafeAreaProvider
    initialMetrics={{
      frame: { x: 0, y: 0, width: 400, height: 800 },
      insets: { top: 0, left: 0, right: 0, bottom: 0 },
    }}
  >
    <AskProvider accountId={accountId}>
      <Page />
    </AskProvider>
  </SafeAreaProvider>
)

const asked = () => screen.queryByText('Sign out of A?') !== null
const later = () => new Promise((r) => setTimeout(r, 0))

describe('A question', () => {
  it('is asked, and acts once', async () => {
    const view = await render(app('a'))
    ask(question)
    await userEvent.setup().press(await screen.findByRole('button', { name: 'Sign out' }))
    expect(act).toHaveBeenCalledTimes(1)
    await view.rerender(app('a'))
    expect(asked()).toBe(false)
  })

  it('goes when the app switches to another account, and does not come back', async () => {
    const view = await render(app('a'))
    ask(question)
    await screen.findByText('Sign out of A?')

    await view.rerender(app('b'))
    expect(asked()).toBe(false)
    await view.rerender(app('a'))
    expect(asked()).toBe(false)
  })

  it('is dropped when what led to it ends after the switch', async () => {
    const view = await render(app('a'))
    const asA = seen.ask!
    await view.rerender(app('b'))

    asA(question)
    await later()
    await view.rerender(app('b'))
    expect(asked()).toBe(false)
    await view.rerender(app('a'))
    expect(asked()).toBe(false)
  })
})
