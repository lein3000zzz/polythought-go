import { render, screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'

import { RunOutput } from './RunOutput'
import type { NodeRun } from './runs'

const run: NodeRun = {
  nodeId: 'code',
  status: 'failed',
  startedAt: '2026-12-11T12:00:00Z',
  finishedAt: '2026-12-11T12:00:01Z',
  input: { main: 2 },
  output: { error: 2 },
  error: 'node "code": 2 items failed: Error: no book',
  logs: [
    { level: 'log', text: 'got 2 items' },
    { level: 'warn', text: 'thin book\n  at 0.41' },
    { level: 'error', text: '<b>no book</b>' },
  ],
}

describe('RunOutput', () => {
  it('shows what the node logged, line by line, as text', () => {
    render(<RunOutput run={run} kept={false} />)

    const logs = within(screen.getByRole('region', { name: 'Logs' }))
    const lines = logs.getAllByRole('listitem')

    expect(lines.map((l) => l.textContent)).toEqual([
      'got 2 items',
      'warn thin book\n  at 0.41',
      'error <b>no book</b>',
    ])
    expect(lines[2]).toHaveClass('text-destructive')
    expect(lines[2].querySelector('b')).toBeNull() // markup the code printed stays text
  })

  it('has no logs section for a node that logged nothing', () => {
    render(<RunOutput run={{ ...run, logs: undefined }} kept={false} />)

    expect(screen.queryByRole('region', { name: 'Logs' })).not.toBeInTheDocument()
    expect(screen.getByText(/2 items failed/)).toBeInTheDocument()
  })
})
