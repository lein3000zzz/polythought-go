import { screen, userEvent } from '@testing-library/react-native'

import { mockRouter } from '@/test/mocks'
import { press, renderSignedOut } from '@/test/render'

import AddAccountScreen from '@/app/add/index'

const type = async (text: string) =>
  userEvent.setup().type(await screen.findByLabelText('Server address'), text)

describe('Add an account', () => {
  it('goes on to sign in at the address typed', async () => {
    await renderSignedOut(<AddAccountScreen />)
    expect(screen.getByRole('button', { name: 'Continue' })).toBeDisabled()

    await type('Polythought.example.com')
    await press('Continue')

    expect(mockRouter.push).toHaveBeenCalledWith({
      pathname: '/add/sign-in',
      params: { server: 'https://polythought.example.com' },
    })
  })

  it('refuses plain http to a public address', async () => {
    await renderSignedOut(<AddAccountScreen />)

    await type('http://polythought.example.com')
    await press('Continue')

    expect(screen.getByText(/^Use https\./)).toBeOnTheScreen()
    expect(mockRouter.push).not.toHaveBeenCalled()
  })

  it('leads to the scanner', async () => {
    await renderSignedOut(<AddAccountScreen />)
    await press('Scan the QR code')
    expect(mockRouter.push).toHaveBeenCalledWith('/add/scan')
  })
})
