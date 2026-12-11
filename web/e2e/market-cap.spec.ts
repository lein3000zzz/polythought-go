import type { Page } from '@playwright/test'

import { createWorkflow, expect, test, unique } from './fixtures'

// The cap on one market across all your workflows: set in Settings at a browser, read by
// tokens, which cannot change it, and checked as every buy is placed.

const noCaps = (page: Page) => page.request.put('/api/v1/me/market-caps', { data: {} })

test('the cap on one market is set in Settings, kept, and refuses a buy over it', async ({
  page,
}) => {
  try {
    await page.goto('/settings/trading')
    await expect(page.getByText('Most in one market, across all my workflows')).toBeVisible()

    await page.getByLabel('On paper, $').fill('1')
    await page.getByLabel('Live, $').fill('40.00')
    await page.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByText('Your cap on one market is saved')).toBeVisible()

    await page.reload()
    await expect(page.getByLabel('On paper, $')).toHaveValue('1.00')
    await expect(page.getByLabel('Live, $')).toHaveValue('40.00')

    const id = await createWorkflow(page, unique('capped'), [
      { id: 'manual', type: 'trigger.manual' },
      { id: 'markets', type: 'polymarket.markets', params: { limit: 1 } },
      {
        id: 'buy',
        type: 'trading.placeOrder',
        params: {
          from: 'settings',
          tokenId: '{{ outcomes[0].tokenId }}',
          side: 'buy',
          price: '0.99',
          shares: '{{ minOrderSize }}',
        },
      },
    ])

    const run = await page.request.post(`/api/v1/workflows/${id}/run`)
    expect(run.status()).toBe(200)

    const books = (await (await page.request.get(`/api/v1/workflows/${id}/orders`)).json()) as {
      orders: { status: string; reason?: string }[]
    }
    expect(books.orders).toHaveLength(1)
    expect(books.orders[0].status).toBe('refused')
    expect(books.orders[0].reason).toContain(
      'would go over the $1.00 your workflows together may put in one market on paper, your cap',
    )
  } finally {
    await noCaps(page)
  }
})

test('a token reads the cap on one market, but cannot change it', async ({
  page,
  playwright,
  baseURL,
}) => {
  const made = await page.request.post('/api/v1/tokens', {
    data: { name: unique('capped'), scopes: ['settings', 'live'] },
  })
  expect(made.status(), await made.text()).toBe(201)
  const token = ((await made.json()) as { token: string }).token

  const script = await playwright.request.newContext({
    baseURL,
    extraHTTPHeaders: { Authorization: `Bearer ${token}` },
  })

  try {
    expect(
      (await page.request.put('/api/v1/me/market-caps', { data: { live: '40' } })).status(),
    ).toBe(204)

    const me = (await (await script.get('/api/v1/me')).json()) as {
      marketCaps?: { paper?: string; live?: string }
    }
    expect(me.marketCaps).toEqual({ live: '40.00' })

    for (const data of [{}, { live: '1000' }, { live: '1' }]) {
      const res = await script.put('/api/v1/me/market-caps', { data })
      expect(res.status(), JSON.stringify(data)).toBe(403)
      expect(await res.text()).toContain('only at a browser')
    }
  } finally {
    await noCaps(page)
    await script.dispose()
  }
})
