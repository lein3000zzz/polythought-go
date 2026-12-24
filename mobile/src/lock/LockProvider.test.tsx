import { act, render, screen, userEvent } from '@testing-library/react-native'
import * as LocalAuthentication from 'expo-local-authentication'
import { AppState, BackHandler, Text, type AppStateStatus } from 'react-native'
import { SafeAreaProvider } from 'react-native-safe-area-context'

import { AskProvider, useAsk } from '@/components/Ask'
import { mockClock, mockSecureValues } from '@/test/mocks'
import { press } from '@/test/render'

import { LockProvider, useLock } from './LockProvider'

const minute = 60_000
let toApp: (s: AppStateStatus) => void

const auth = jest.mocked(LocalAuthentication)

function Page() {
  const ask = useAsk()
  const lock = useLock()
  return (
    <>
      <Text>secret</Text>
      <Text
        accessibilityRole="button"
        onPress={() => ask({ title: 'Really?', message: 'secret question', choices: [] })}
      >
        Ask
      </Text>
      <Text
        accessibilityRole="button"
        onPress={() => void lock.whilePaused(() => new Promise(() => undefined))}
      >
        Permission
      </Text>
    </>
  )
}

const app = (enabled = true) => (
  <SafeAreaProvider
    initialMetrics={{
      frame: { x: 0, y: 0, width: 400, height: 800 },
      insets: { top: 0, left: 0, right: 0, bottom: 0 },
    }}
  >
    <LockProvider enabled={enabled}>
      <AskProvider>
        <Page />
      </AskProvider>
    </LockProvider>
  </SafeAreaProvider>
)

beforeEach(() => {
  jest.spyOn(AppState, 'addEventListener').mockImplementation((_type, listener) => {
    toApp = listener as typeof toApp
    return { remove: () => undefined } as ReturnType<typeof AppState.addEventListener>
  })
  auth.authenticateAsync.mockClear()
})
afterEach(() => jest.restoreAllMocks())

const state = (s: AppStateStatus) => act(async () => toApp(s))
const away = async (ms: number) => {
  await state('background')
  mockClock.elapsed += ms
  await state('active')
}
const refuseOnce = () =>
  auth.authenticateAsync.mockResolvedValueOnce({ success: false, error: 'user_cancel' })

const locked = () => screen.queryByText('Polythought is locked') !== null
const reachable = (text: string) =>
  screen.queryByText(text, { includeHiddenElements: false }) !== null

describe('The app lock', () => {
  it('locks as the app starts, hiding the page, until the phone knows the user', async () => {
    refuseOnce()
    await render(app())
    expect(locked()).toBe(true)
    expect(reachable('secret')).toBe(false)

    await press('Unlock')
    expect(locked()).toBe(false)
    expect(reachable('secret')).toBe(true)
  })

  it('locks after the chosen time away, and not before', async () => {
    await render(app())
    expect(locked()).toBe(false)

    await away(5 * minute - 1)
    expect(locked()).toBe(false)
    refuseOnce()
    await away(5 * minute)
    expect(locked()).toBe(true)
  })

  it('locks at once when so chosen', async () => {
    mockSecureValues.set('lock.after', '0')
    await render(app())
    refuseOnce()
    await away(1)
    expect(locked()).toBe(true)
  })

  it('covers the page in the background', async () => {
    await render(app())
    await state('background')
    expect(screen.getByTestId('cover')).toBeOnTheScreen()
    expect(reachable('secret')).toBe(false)
    await state('active')
    expect(screen.queryByTestId('cover')).toBeNull()
  })

  it('lets a permission dialog take a minute, and no more', async () => {
    mockSecureValues.set('lock.after', '0')
    await render(app())
    await userEvent.setup().press(screen.getByRole('button', { name: 'Permission' }))

    await away(minute - 1)
    expect(locked()).toBe(false)
    refuseOnce()
    await away(minute)
    expect(locked()).toBe(true)
  })

  it('hides a question asked before it locked', async () => {
    await render(app())
    await userEvent.setup().press(screen.getByRole('button', { name: 'Ask' }))
    expect(reachable('secret question')).toBe(true)

    refuseOnce()
    await away(6 * minute)
    expect(locked()).toBe(true)
    expect(reachable('secret question')).toBe(false)
  })

  it('takes the back button, so it never reaches the hidden page', async () => {
    const exit = jest.spyOn(BackHandler, 'exitApp').mockImplementation(() => undefined)
    const add = jest.spyOn(BackHandler, 'addEventListener')
    refuseOnce()
    await render(app())

    const [, onBack] = add.mock.lastCall!
    expect(onBack({} as never)).toBe(true)
    expect(exit).toHaveBeenCalled()
    expect(locked()).toBe(true)
  })

  it('stays locked when the prompt fails to show', async () => {
    auth.authenticateAsync.mockRejectedValueOnce(new Error('no activity'))
    await render(app())
    expect(locked()).toBe(true)
    expect(screen.getByRole('button', { name: 'Unlock' })).toBeEnabled()
  })

  it('is not fooled by the clock on the screen set back', async () => {
    await render(app())
    const today = Date.now()
    const date = jest.spyOn(Date, 'now')
    await state('background')
    mockClock.elapsed += 6 * minute
    date.mockReturnValue(today + 1000)
    refuseOnce()
    await state('active')
    expect(locked()).toBe(true)
  })

  it('locks when the running time started anew, as after a restart', async () => {
    await render(app())
    await state('background')
    mockClock.elapsed = 5000
    refuseOnce()
    await state('active')
    expect(locked()).toBe(true)
  })

  it('looks for a screen lock again before it goes on without one', async () => {
    auth.getEnrolledLevelAsync.mockResolvedValueOnce(LocalAuthentication.SecurityLevel.NONE)
    await render(app())
    expect(await screen.findByText(/This phone has no screen lock/)).toBeOnTheScreen()

    // One was set meanwhile, in Android's settings.
    refuseOnce()
    await press('Go on without a lock')
    expect(auth.authenticateAsync).toHaveBeenCalledTimes(1)
    expect(locked()).toBe(true)
  })

  it('says it cannot protect a phone with no screen lock, and lets the user go on', async () => {
    auth.getEnrolledLevelAsync
      .mockResolvedValueOnce(LocalAuthentication.SecurityLevel.NONE)
      .mockResolvedValueOnce(LocalAuthentication.SecurityLevel.NONE)
    await render(app())
    expect(screen.getByText(/This phone has no screen lock/)).toBeOnTheScreen()
    await press('Go on without a lock')
    expect(locked()).toBe(false)
  })

  it('does not ask as the first account is added', async () => {
    const view = await render(app(false))
    await view.rerender(app(true))
    expect(locked()).toBe(false)
    expect(auth.authenticateAsync).not.toHaveBeenCalled()
  })
})
