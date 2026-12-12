import { canvasNode, createWorkflow, expect, test, unique } from './fixtures'

// A day in the past, as datetime-local inputs take it, in UTC.
function pastDay(daysAgo: number): { from: string; to: string } {
  const midnight = new Date()
  midnight.setUTCHours(0, 0, 0, 0)

  const at = (days: number) =>
    new Date(midnight.getTime() - days * 24 * 60 * 60 * 1000).toISOString().slice(0, 16)

  return { from: at(daysAgo), to: at(daysAgo - 1) }
}

// A schedule every hour, logging: it reads nothing of Polymarket, so it runs anywhere.
const hourly = [
  { id: 'every', type: 'trigger.schedule', params: { mode: 'every', interval: '1h' } },
  { id: 'log', type: 'output.log' },
]

test('a backtest from the editor replays a past day and opens its runs', async ({ page }) => {
  const id = await createWorkflow(page, unique('backtest'), hourly)
  const day = pastDay(2)

  await page.goto(`/workflows/${id}`)
  await page.getByRole('button', { name: 'Backtest', exact: true }).click()

  const dialog = page.getByRole('dialog', { name: 'Backtest' })
  await dialog.getByLabel('From (UTC)').fill(day.from)
  await dialog.getByLabel('To (UTC)').fill(day.to)
  await dialog.getByLabel('Starting cash ($)').fill('500')
  await dialog.getByRole('button', { name: 'Start backtest' }).click()

  // It runs in the background; the dialog follows it to its end.
  const shown = dialog.getByRole('region', { name: 'The backtest' })
  await expect(shown.getByText('Done')).toBeVisible({ timeout: 60_000 })
  await expect(shown.getByRole('progressbar', { name: 'Progress' })).toHaveAttribute(
    'aria-valuenow',
    '100',
  )
  await expect(shown.getByText('$500.00').first()).toBeVisible()

  // Once an hour for a day, from its start.
  await expect(shown.getByText('24', { exact: true }).first()).toBeVisible()

  // Two days back, prices are a minute apart, each known once its minute ended.
  await expect(shown.getByText('1 minute, up to 1 minute late')).toBeVisible()

  const runs = shown.getByRole('region', { name: 'Runs' })
  await expect(runs.getByRole('button')).toHaveCount(24)
  await runs.getByRole('button').first().click()

  // A run opens on the canvas, as an execution does, at its simulated time.
  await expect(dialog).toBeHidden()
  await expect(page.getByText(/Backtest run at/)).toBeVisible()
  await expect(canvasNode(page, 'log').getByLabel('Succeeded')).toBeVisible()

  // Kept apart: the workflow's executions do not list it.
  await page.getByRole('button', { name: 'History' }).click()
  await expect(
    page.getByRole('region', { name: 'History' }).getByText(/No executions yet/),
  ).toBeVisible()
})

test('a backtest names the node that cannot see the past', async ({ page }) => {
  const id = await createWorkflow(page, unique('backtest refused'), [
    hourly[0],
    {
      id: 'fetch',
      type: 'http.request',
      name: 'Fetch prices',
      params: { url: 'https://example.invalid/' },
    },
  ])
  const day = pastDay(3)

  await page.goto(`/workflows/${id}`)
  await page.getByRole('button', { name: 'Backtest', exact: true }).click()

  const dialog = page.getByRole('dialog', { name: 'Backtest' })
  await dialog.getByLabel('From (UTC)').fill(day.from)
  await dialog.getByLabel('To (UTC)').fill(day.to)
  await dialog.getByRole('button', { name: 'Start backtest' }).click()

  await expect(dialog.getByText('The backtest did not start')).toBeVisible()
  await expect(dialog.getByText(/"Fetch prices" cannot see the past as it was/)).toBeVisible()
})

test('a backtest asks to save first', async ({ page }) => {
  const id = await createWorkflow(page, unique('backtest unsaved'), hourly)

  await page.goto(`/workflows/${id}`)
  await page.getByLabel('Workflow name').fill(unique('renamed, not saved'))

  await page.getByRole('button', { name: 'Backtest', exact: true }).click()

  const dialog = page.getByRole('dialog', { name: 'Backtest' })
  await expect(dialog.getByText(/Save your changes first/)).toBeVisible()
  await expect(dialog.getByRole('button', { name: 'Start backtest' })).toBeDisabled()
})
