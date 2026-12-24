import { act, screen } from '@testing-library/react-native'

import { mockCamera, mockParams, mockRouter } from '@/test/mocks'
import { press, renderSignedOut } from '@/test/render'

import PairScreen from '@/app/pair'
import ScanScreen from '@/app/add/scan'

const link = 'polythought://pair?server=https%3A%2F%2Fpolythought.example.com&code=ABCDEFGHJKMN'
const signIn = {
  pathname: '/add/sign-in',
  params: { server: 'https://polythought.example.com', code: 'ABCDEFGHJKMN' },
}

describe('Scan the QR code', () => {
  it('reads a pairing code once, and goes on to sign in with it', async () => {
    await renderSignedOut(<ScanScreen />)

    await act(async () => {
      mockCamera.scan(link)
      mockCamera.scan(link)
    })

    expect(mockRouter.replace).toHaveBeenCalledTimes(1)
    expect(mockRouter.replace).toHaveBeenCalledWith(signIn)
  })

  it('refuses any other code, and keeps looking', async () => {
    await renderSignedOut(<ScanScreen />)

    for (const hostile of [
      'https://example.com/',
      `${link}&replaces=acc-1`,
      link.replace('https%3A', 'http%3A'),
    ]) {
      await act(async () => mockCamera.scan(hostile))
      expect(screen.getByText(/not a Polythought pairing code|^Use https/)).toBeOnTheScreen()
    }
    expect(mockRouter.replace).not.toHaveBeenCalled()

    await act(async () => mockCamera.scan(link))
    expect(mockRouter.replace).toHaveBeenCalledWith(signIn)
  })

  it('asks for the camera first', async () => {
    mockCamera.granted = false
    await renderSignedOut(<ScanScreen />)

    await press('Allow the camera')
    await act(async () => mockCamera.scan(link))
    expect(mockRouter.replace).toHaveBeenCalledWith(signIn)
  })

  it('lets the user type the address with no camera allowed', async () => {
    mockCamera.granted = false
    mockCamera.answer = 'denied'
    await renderSignedOut(<ScanScreen />)

    await press('Allow the camera')
    // Refused once, Android may be asked again.
    expect(screen.getByRole('button', { name: 'Allow the camera' })).toBeOnTheScreen()
    await press('Type the address')
    expect(mockRouter.replace).toHaveBeenCalledWith('/add')
  })

  it('says where to turn the camera on once Android no longer asks', async () => {
    mockCamera.granted = false
    mockCamera.answer = 'never_ask_again'
    await renderSignedOut(<ScanScreen />)

    await press('Allow the camera')
    expect(screen.queryByRole('button', { name: 'Allow the camera' })).toBeNull()
    expect(screen.getByText(/Turn it on in Android Settings/)).toBeOnTheScreen()
  })
})

describe('A pairing link opened from outside', () => {
  it('goes to sign in, which asks before anything is sent', async () => {
    mockParams.current = { server: 'https://polythought.example.com', code: 'ABCDEFGHJKMN' }
    await renderSignedOut(<PairScreen />)
    expect(mockRouter.replace).toHaveBeenCalledWith(signIn)
  })

  it('is refused with anything more or less than a server and a code', async () => {
    mockParams.current = {
      server: 'https://polythought.example.com',
      code: 'ABCDEFGHJKMN',
      replaces: 'acc-1',
    }
    await renderSignedOut(<PairScreen />)
    expect(screen.getByText(/not a Polythought pairing code/)).toBeOnTheScreen()
    expect(mockRouter.replace).not.toHaveBeenCalled()
  })
})
