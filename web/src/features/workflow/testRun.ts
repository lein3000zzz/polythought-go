import type { Schemas } from '@/api/client'

import type { FlowNode } from './graph'
import { paramPorts } from './graph'

type ItemField = Schemas['ItemField']

export const manualType = 'trigger.manual'
export const scheduleType = 'trigger.schedule'
export const inboundType = 'trigger.webhook'
export const walletType = 'trigger.walletActivity'
export const questionType = 'telegram.ask'

/** Whether a trigger needs no item: it starts as if run by hand, or its time had come. */
export function needsNoItem(type: string): boolean {
  return type === manualType || type === scheduleType
}

/** The draft's triggers, in the canvas's order. */
export function triggersOf(nodes: readonly FlowNode[]): FlowNode[] {
  return nodes.filter((n) => n.data.type?.trigger)
}

/** A node's name as the canvas shows it. */
export function nodeLabel(n: FlowNode): string {
  return n.data.spec.name || n.data.type?.label || n.data.spec.type
}

/** The Telegram questions of the draft, each with its buttons, for answering up front. */
export function questionsOf(nodes: readonly FlowNode[]): { node: FlowNode; options: string[] }[] {
  return nodes
    .filter((n) => n.data.spec.type === questionType)
    .map((n) => ({ node: n, options: paramPorts(n.data) }))
}

/**
 * An item of a trigger's fields, each with a value of its kind, for a user to fill in:
 * the first of its options, zero, now, empty. Optional fields are left out.
 */
export function itemTemplate(
  fields: readonly ItemField[],
  now = new Date(),
): Record<string, unknown> {
  const item: Record<string, unknown> = {}

  for (const f of fields) {
    if (!f.optional) item[f.name] = valueOf(f, now)
  }

  return item
}

function valueOf(f: ItemField, now: Date): unknown {
  if (f.options && f.options.length > 0) return f.options[0]

  switch (f.kind) {
    case 'text':
      return ''
    case 'number':
      return 0
    case 'decimal':
      return '0'
    case 'bool':
      return false
    case 'time':
      return now.toISOString()
    case 'list':
      return []
    case 'object':
      return itemTemplate(f.fields ?? [], now)
    default:
      return null
  }
}

/** A query as lines of name=value, each name's values in order; blank lines skipped. */
export function parseQuery(text: string): Record<string, string[]> {
  const query: Record<string, string[]> = {}

  for (const line of text.split('\n')) {
    const trimmed = line.trim()
    if (!trimmed) continue

    const at = trimmed.indexOf('=')
    const name = (at < 0 ? trimmed : trimmed.slice(0, at)).trim()
    const value = at < 0 ? '' : trimmed.slice(at + 1).trim()

    if (name) query[name] = [...(query[name] ?? []), value]
  }

  return query
}

/** JSON text as a value; undefined for none, or a message for what is not JSON. */
export function parseJSON(text: string): { value?: unknown; error?: string } {
  if (!text.trim()) return {}

  try {
    return { value: JSON.parse(text) as unknown }
  } catch (e) {
    return { error: e instanceof Error ? e.message : 'It is not JSON.' }
  }
}

/** What a kind of thing a test run kept is, as people say it. */
export const sentKinds: Record<string, string> = {
  telegram: 'Telegram message',
  question: 'Telegram question',
  webhook: 'Webhook',
  http: 'HTTP request',
  dataset: 'Dataset rows',
  agentTask: 'Task for your agents',
}
