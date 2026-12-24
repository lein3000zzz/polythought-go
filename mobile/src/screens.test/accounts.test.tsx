import { act, screen, waitFor } from '@testing-library/react-native'

import type { Account } from '@/accounts/store'
import { confirmations, me, stats } from '@/test/fixtures'
import { mockRouter } from '@/test/mocks'
import {
  freshTokens,
  memoryPersister,
  newManager,
  press,
  renderWith,
  testAccount,
} from '@/test/render'
import { fakeServer, json } from '@/test/server'

import HomeScreen from '@/app/(main)/index'
import AccountsScreen from '@/app/accounts'
import SignedOutScreen from '@/app/signed-out'

const other: Account = {
  ...testAccount,
  id: 'acc-2',
  server: 'https://other.example.com',
  host: 'other.example.com',
  email: 'grace@example.com',
  userId: 'user-2',
  deviceId: 'dev-2',
  keyAlias: 'polythought-account-acc-2',
}

function twoServers() {
  const first = fakeServer(testAccount.server)
  const second = fakeServer(other.server)
  for (const [server, profit] of [
    [first, '12.4'],
    [second, '99.7'],
  ] as const) {
    server.on('GET /me', () => json(me()))
    server.on('GET /workflows/stats', () =>
      json({ ...stats, workflows: [], paper: { ...stats.paper, profit } }),
    )
    server.on('GET /me/confirmations', () => json(confirmations(0)))
  }
  const manager = newManager((url, init) =>
    url.startsWith(first.origin) ? first.fetch(url, init) : second.fetch(url, init),
  )
  return { first, second, manager }
}

describe('Accounts', () => {
  it('lists every account with its server, and switches between them', async () => {
    const { manager } = twoServers()
    await manager.add(testAccount, freshTokens(1))
    await manager.add(other, freshTokens(2))
    await renderWith(manager, <AccountsScreen />, () => memoryPersister())

    expect(
      screen.getByRole('button', { name: 'grace@example.com. other.example.com. In use' }),
    ).toBeSelected()
    await press('ada@example.com. polythought.example.com')

    await waitFor(() => expect(mockRouter.replace).toHaveBeenCalledWith('/'))
    expect(manager.getState().active?.id).toBe('acc-1')

    await press('Add an account')
    expect(mockRouter.push).toHaveBeenCalledWith('/add')
  })

  it('never shows one account’s data under another, on a page that stayed', async () => {
    const { first, second, manager } = twoServers()
    await manager.add(testAccount, freshTokens(1))
    await manager.add(other, freshTokens(2))
    const kept = new Map([
      ['acc-1', memoryPersister()],
      ['acc-2', memoryPersister()],
    ])
    await renderWith(manager, <HomeScreen />, (id) => kept.get(id)!)
    expect(await screen.findByLabelText(/^Paper: .*up \$99\.70, 2 workflows$/)).toBeOnTheScreen()

    await act(() => manager.switchTo('acc-1'))

    expect(await screen.findByLabelText(/^Paper: .*up \$12\.40, 2 workflows$/)).toBeOnTheScreen()
    expect(screen.queryByLabelText(/99\.70/)).toBeNull()

    // Each account's token went to its own server, and its data to its own cache.
    expect(new Set(first.log.map((l) => l.token))).toEqual(new Set(['pd_1']))
    expect(new Set(second.log.map((l) => l.token))).toEqual(new Set(['pd_2']))
    const cache = async (id: string) => JSON.stringify(await kept.get(id)!.restoreClient())
    expect(await cache('acc-1')).toContain('12.4')
    expect(await cache('acc-1')).not.toContain('99.7')
    expect(await cache('acc-2')).toContain('99.7')
    expect(await cache('acc-2')).not.toContain('12.4')
    // And no token went to either.
    for (const id of kept.keys()) expect(await cache(id)).not.toMatch(/pdr?_\d/)
  })
})

describe('Signed out on this phone', () => {
  it('says why, and signs in again at the same server', async () => {
    const { manager } = twoServers()
    await manager.add(testAccount, freshTokens(1))
    await manager.markSignedOut('acc-1', 'copied')
    await renderWith(manager, <SignedOutScreen />, () => memoryPersister())

    expect(screen.getByText(/its sign-in was used twice/)).toBeOnTheScreen()
    await press('Sign in again')
    expect(mockRouter.push).toHaveBeenCalledWith({
      pathname: '/add/sign-in',
      params: { server: testAccount.server, replaces: 'acc-1' },
    })

    await press('Remove this account')
    await waitFor(() => expect(manager.getState().accounts).toEqual([]))
  })
})
