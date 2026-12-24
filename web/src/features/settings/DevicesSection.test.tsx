import '@/test/browser'

import { screen, within } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'

import type { Schemas } from '@/api/client'
import { signedIn } from '@/test/fixtures'
import { renderApp } from '@/test/render'
import { server } from '@/test/server'

const pixel: Schemas['Device'] = {
  id: 'd-1',
  name: 'Pixel 9',
  platform: 'android',
  createdAt: '2026-12-01T10:00:00Z',
  lastSeenAt: '2026-12-12T09:00:00Z',
  current: false,
  push: 'off',
}

const iphone: Schemas['Device'] = {
  id: 'd-2',
  name: 'iPhone',
  platform: 'ios',
  createdAt: '2026-12-02T10:00:00Z',
  lastSeenAt: '2026-12-02T10:00:00Z',
  current: false,
  push: 'off',
}

describe('devices', () => {
  it('shows how each phone takes alerts, and sends a test to one that does', async () => {
    const fcmPhone = { ...pixel, push: 'fcm' as const }
    const upPhone = { ...iphone, push: 'unifiedpush' as const }
    const quiet = { ...pixel, id: 'd-3', name: 'Old Pixel' }
    const tested: string[] = []

    server.use(
      signedIn,
      http.get('/api/v1/me/devices', () =>
        HttpResponse.json({ devices: [fcmPhone, upPhone, quiet] }),
      ),
      http.post('/api/v1/me/devices/:id/push/test', ({ params }) => {
        tested.push(params.id as string)
        return params.id === 'd-2'
          ? HttpResponse.json(
              {
                error: {
                  code: 'push_failed',
                  message:
                    "the test alert did not reach the phone's push service: the endpoint at ntfy.example answered 400",
                },
              },
              { status: 502 },
            )
          : new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp('/settings/devices')

    const row = (name: string) => screen.getByText(name).closest('tr') as HTMLElement

    expect(await screen.findByRole('columnheader', { name: 'Alerts' })).toBeInTheDocument()
    expect(row('Pixel 9')).toHaveTextContent('Firebase')
    expect(row('iPhone')).toHaveTextContent('UnifiedPush')
    expect(row('Old Pixel')).toHaveTextContent('Off')
    expect(
      screen.queryByRole('button', { name: 'Send a test alert to Old Pixel' }),
    ).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Send a test alert to Pixel 9' }))
    expect(await screen.findByText('Test alert sent to Pixel 9')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Send a test alert to iPhone' }))
    expect(await screen.findByText(/answered 400/)).toBeInTheDocument()

    expect(tested).toEqual(['d-1', 'd-2'])
  })

  it('lists the phones and signs one out', async () => {
    let devices = [pixel]
    let revoked = ''

    server.use(
      signedIn,
      http.get('/api/v1/me/devices', () => HttpResponse.json({ devices })),
      http.delete('/api/v1/me/devices/:id', ({ params }) => {
        revoked = params.id as string
        devices = []
        return new HttpResponse(null, { status: 204 })
      }),
    )
    const { user } = renderApp('/settings/devices')

    const row = (await screen.findByText('Pixel 9')).closest('tr')
    expect(row).toHaveTextContent('Android')

    await user.click(screen.getByRole('button', { name: 'Revoke Pixel 9' }))
    await user.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Revoke' }),
    )

    expect(await screen.findByText('No phones signed in.')).toBeInTheDocument()
    expect(revoked).toBe('d-1')
  })

  it('connects a phone by a QR code, or the address and code to type, and notices it', async () => {
    let devices = [pixel]

    server.use(
      signedIn,
      http.get('/api/v1/me/devices', () => HttpResponse.json({ devices })),
      http.post('/api/v1/me/devices/pairing', () =>
        HttpResponse.json(
          {
            code: 'ABCD-EFGH-JKMN',
            expiresAt: new Date(Date.now() + 10 * 60_000).toISOString(),
            server: 'https://poly.example',
            qr: 'polythought://pair?server=https%3A%2F%2Fpoly.example&code=ABCDEFGHJKMN',
          } satisfies Schemas['Pairing'],
          { status: 201 },
        ),
      ),
    )
    const { user } = renderApp('/settings/devices')

    await user.click(await screen.findByRole('button', { name: 'Connect a phone' }))

    expect(await screen.findByTestId('pairing-code')).toHaveTextContent('ABCD-EFGH-JKMN')
    expect(screen.getByText('https://poly.example')).toBeInTheDocument()
    expect(
      screen.getByRole('img', { name: 'QR code that connects a phone to your account' }),
    ).toBeInTheDocument()

    // The phone pairs: the page notices and puts the code away.
    devices = [iphone, pixel]
    expect(
      await screen.findByText('iPhone is connected', {}, { timeout: 5_000 }),
    ).toBeInTheDocument()
    expect(screen.queryByTestId('pairing-code')).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Done' }))
    expect(screen.getByRole('button', { name: 'Connect a phone' })).toBeInTheDocument()
    expect(screen.getByText('iPhone').closest('tr')).toHaveTextContent('iOS')
  })

  it('connects a phone only once the phones signed in are listed', async () => {
    let list: () => void = () => {}
    const listed = new Promise<void>((resolve) => {
      list = resolve
    })

    server.use(
      signedIn,
      http.get('/api/v1/me/devices', async () => {
        await listed
        return HttpResponse.json({ devices: [pixel] })
      }),
    )
    renderApp('/settings/devices')

    // Otherwise a phone signed in already would be taken for the one the code connects.
    expect(await screen.findByRole('button', { name: 'Connect a phone' })).toBeDisabled()

    list()

    expect(await screen.findByText('Pixel 9')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Connect a phone' })).toBeEnabled()
  })

  it('is counted on the overview', async () => {
    server.use(
      signedIn,
      http.get('/api/v1/me/devices', () => HttpResponse.json({ devices: [pixel, iphone] })),
    )
    renderApp('/settings')

    expect(await screen.findByText('2 phones')).toBeInTheDocument()
  })
})
