/**
 * The query keys, one cache for each account. A workflow's keys start with its own, so
 * invalidating keys.workflow(id) reaches all of them, and keys.workflows every one.
 */
export const keys = {
  me: ['me'] as const,
  stats: ['stats'] as const,
  confirmations: ['confirmations'] as const,
  version: ['version'] as const,
  workflows: ['workflow'] as const,
  workflow: (id: string) => ['workflow', id] as const,
  executions: (id: string) => ['workflow', id, 'executions'] as const,
  orders: (id: string) => ['workflow', id, 'orders'] as const,
  trading: (id: string) => ['workflow', id, 'trading'] as const,
  setup: (id: string) => ['workflow', id, 'setup'] as const,
}
