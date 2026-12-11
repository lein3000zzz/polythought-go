import { canvasNode, createWorkflow, expect, test, unique } from './fixtures'

type Execution = {
  id: string
  status: string
  error?: string
  runs: { nodeId: string; status: string; output?: Record<string, number> }[]
  test?: {
    draft?: boolean
    sent: { nodeId: string; kind: string; to: string; method?: string; payload?: unknown }[]
    notes: { nodeId: string; text: string }[]
  }
}

// What a test run must not do, in one workflow: remember, post, send a request that
// changes something, and wait an hour.
const chain = [
  { id: 'hook', type: 'trigger.webhook' },
  { id: 'dedupe', type: 'logic.dedupe', params: { field: 'body.id' } },
  {
    id: 'notify',
    type: 'output.webhook',
    params: { url: 'https://example.invalid/hook', format: 'json' },
  },
  {
    id: 'post',
    type: 'http.request',
    params: { method: 'POST', url: 'https://example.invalid/api', body: '{"seen": true}' },
  },
  { id: 'wait', type: 'logic.wait', params: { for: '1h' } },
  { id: 'log', type: 'output.log' },
]

test('a test run from the editor changes nothing real and says what it would have sent', async ({
  page,
}) => {
  const id = await createWorkflow(page, unique('test run'), chain)

  await page.goto(`/workflows/${id}`)
  await page.getByRole('button', { name: 'Test run' }).click()

  const dialog = page.getByRole('dialog', { name: 'Test run' })
  await dialog.getByLabel('Body, as JSON').fill('{"id": "a1", "temperature": 72}')
  await dialog.getByRole('button', { name: 'Run test' }).click()

  await expect(page.getByText(/Test run at/)).toBeVisible()
  await expect(canvasNode(page, 'log').getByLabel('Succeeded')).toBeVisible()

  const settings = page.getByRole('complementary', { name: 'Settings' })
  await expect(settings.getByText(/nothing real changed/)).toBeVisible()
  await expect(settings.getByText('to https://example.invalid/hook')).toBeVisible()
  await expect(settings.getByText('to https://example.invalid/api')).toBeVisible()
  await expect(settings.getByText(/A test run does not wait/)).toBeVisible()

  // Kept apart: the executions list has none, the test runs list has it.
  await page.getByRole('button', { name: 'History' }).click()
  const history = page.getByRole('region', { name: 'History' })
  await expect(history.getByText(/No executions yet/)).toBeVisible()
  await history.getByRole('tab', { name: 'Test runs' }).click()
  await expect(history.getByRole('button').filter({ hasText: 'hook' })).toHaveCount(1)
})

test('test runs keep to themselves: the workflow’s memory and executions stay as they were', async ({
  page,
}) => {
  const id = await createWorkflow(page, unique('test run api'), chain)

  const testRun = async () => {
    const res = await page.request.post(`/api/v1/workflows/${id}/test-runs`, {
      data: { body: { id: 'same' } },
    })
    expect(res.status(), await res.text()).toBe(200)

    return (await res.json()) as Execution
  }

  // The same item twice: Only new passes it both times, as each run remembers on its own.
  for (const run of [await testRun(), await testRun()]) {
    expect(run.status, run.error).toBe('succeeded')
    expect(run.runs.find((r) => r.nodeId === 'dedupe')?.output).toEqual({ main: 1 })
    expect(run.test?.sent.map((s) => `${s.nodeId}:${s.kind}`)).toEqual([
      'notify:webhook',
      'post:http',
    ])
  }

  const memory = await page.request.get(`/api/v1/workflows/${id}/nodes/dedupe/memory`)
  expect(((await memory.json()) as { count: number }).count).toBe(0)

  const executions = await page.request.get(`/api/v1/workflows/${id}/executions`)
  expect(((await executions.json()) as { executions: unknown[] }).executions).toHaveLength(0)

  const tests = await page.request.get(`/api/v1/workflows/${id}/test-runs`)
  expect(((await tests.json()) as { executions: unknown[] }).executions).toHaveLength(2)

  // An item that is not what the trigger emits is refused, saying why.
  const bad = await page.request.post(`/api/v1/workflows/${id}/test-runs`, {
    data: { item: { body: {}, query: {}, receivedAt: 'yesterday' } },
  })
  expect(bad.status()).toBe(400)
  expect(await bad.text()).toContain('receivedAt')
})
