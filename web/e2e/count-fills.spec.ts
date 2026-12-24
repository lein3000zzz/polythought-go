import { canvasNode, createWorkflow, expect, test, unique } from './fixtures'

// A Throttle that counts fills: the items it lets through hold their places pending, and
// with no order placed for them, the places are free again once the run is over. Only new
// after it, counting as items pass, tells the second run from the first: it lets nothing
// through again.
test('a throttle counting fills frees the places of items that placed no order', async ({
  page,
}) => {
  test.setTimeout(60_000)

  const id = await createWorkflow(page, unique('count fills'), [
    { id: 'manual', type: 'trigger.manual' },
    { id: 'markets', type: 'polymarket.markets', params: { limit: 5 } },
    {
      id: 'throttle',
      type: 'logic.throttle',
      params: { limit: 2, per: '24h', count: 'filled' },
    },
    { id: 'dedupe', type: 'logic.dedupe', params: { field: 'id' } },
    { id: 'log', type: 'output.log' },
  ])

  await page.goto(`/workflows/${id}`)
  const settings = page.getByRole('complementary', { name: 'Settings' })

  const counts = async () => {
    await canvasNode(page, 'throttle').click()
    await expect(settings.getByRole('heading', { level: 3 }).first()).toBeVisible()
    const headings = await settings.getByRole('heading', { level: 3 }).allTextContents()

    return Object.fromEntries(
      headings
        .filter((h) => h.includes(' · '))
        .map((h) => {
          const [port, rest] = h.split(' · ')
          return [port, Number.parseInt(rest)]
        }),
    )
  }

  // The markets are Polymarket's own, live: a slow answer is waited for, and asked again.
  const live = { timeout: 20_000 }

  await page.getByRole('button', { name: 'Run', exact: true }).click()
  await expect(canvasNode(page, 'log').getByLabel('Succeeded')).toBeVisible(live)
  expect(await counts()).toEqual({ main: 2, limited: 3 })
  await expect(
    settings.getByText(
      '2 items passed pending a fill: each counts once an order placed for it fills.',
    ),
  ).toBeVisible()

  // No order was placed for them: nothing counted, so the same two go through again.
  await page.getByRole('button', { name: 'Run', exact: true }).click()
  await expect(canvasNode(page, 'log').getByLabel('Skipped')).toBeVisible(live)
  expect(await counts()).toEqual({ main: 2, limited: 3 })

  await page.getByRole('tab', { name: 'Settings' }).click()
  const count = settings.getByLabel('Count', { exact: true })
  await expect(count).toHaveValue('filled')
  await expect(count.locator('option')).toHaveText(['Default (passed)', 'passed', 'filled'])
  await expect(settings.getByText('Remembers nothing yet')).toBeVisible()
})
