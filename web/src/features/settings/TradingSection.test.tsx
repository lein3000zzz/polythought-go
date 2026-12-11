import '@/test/browser'

import { screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'

import type { Schemas } from '@/api/client'
import { alice } from '@/test/fixtures'
import { renderApp } from '@/test/render'
import { server } from '@/test/server'

// serving keeps the caps the page sets, as the server does.
function serving(own: Schemas['MarketCaps'] = {}) {
  const sent: Schemas['MarketCaps'][] = []
  let marketCaps = own

  server.use(
    http.get('/api/v1/me', () => HttpResponse.json({ ...alice, marketCaps })),
    http.put('/api/v1/me/market-caps', async ({ request }) => {
      const body = (await request.json()) as Schemas['MarketCaps']
      if (body.live === '0') {
        return HttpResponse.json(
          {
            error: {
              code: 'invalid_input',
              message: 'invalid input: the live cap is more than $0, or none',
            },
          },
          { status: 400 },
        )
      }

      sent.push(body)
      marketCaps = body

      return new HttpResponse(null, { status: 204 })
    }),
  )

  return sent
}

describe('the cap on one market in Settings', () => {
  it('sets paper and live apart; empty is no cap', async () => {
    const sent = serving({ live: '40.00' })
    const { user } = renderApp('/settings/trading')

    const live = await screen.findByLabelText('Live, $')
    expect(live).toHaveValue('40.00')

    const paper = screen.getByLabelText('On paper, $')
    expect(paper).toHaveValue('')
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()

    await user.type(paper, '25.50')
    await user.clear(live)
    await user.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(sent).toEqual([{ paper: '25.50' }]))
    expect(await screen.findByText('Your cap on one market is saved')).toBeInTheDocument()
  })

  it('says why the server refuses a cap', async () => {
    serving()
    const { user } = renderApp('/settings/trading')

    await user.type(await screen.findByLabelText('Live, $'), '0')
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect(await screen.findByText(/the live cap is more than \$0, or none/)).toBeInTheDocument()
  })

  it('is found by searching Settings', async () => {
    serving({ paper: '10.00' })
    const { user } = renderApp('/settings')

    expect(
      await screen.findByText('In one market: $10.00 on paper, no cap live'),
    ).toBeInTheDocument()

    await user.type(screen.getByRole('searchbox'), 'market cap')
    expect(
      await screen.findByText('Most in one market, across all my workflows'),
    ).toBeInTheDocument()
  })
})
