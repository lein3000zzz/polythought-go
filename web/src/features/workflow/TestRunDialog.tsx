import { useId, useState } from 'react'
import { toast } from 'sonner'

import type { Schemas } from '@/api/client'
import { type TestRunRequest, type TestTrade, useTestRun, useTestTrades } from '@/api/testruns'
import { ErrorAlert } from '@/components/ErrorAlert'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { formatDateTime, formatDollars, formatShares, shortAddress } from '@/lib/format'

import type { Definition, FlowNode } from './graph'
import { localAgentType } from './TaskStatus'
import {
  inboundType,
  itemTemplate,
  needsNoItem,
  nodeLabel,
  parseJSON,
  parseQuery,
  questionsOf,
  triggersOf,
  walletType,
} from './testRun'

type Props = {
  workflowId: string
  definition: Definition // the draft, unsaved changes and all
  nodes: readonly FlowNode[]
  unapplied: boolean // the Code view has code not applied to the canvas
  onClose: () => void
  onDone: (execution: Schemas['Execution']) => void
}

/**
 * Asks for a test run of the draft: which trigger it starts from, what that trigger would
 * have emitted, and what to answer the questions it asks. Nothing real changes.
 */
export function TestRunDialog({
  workflowId,
  definition,
  nodes,
  unapplied,
  onClose,
  onDone,
}: Props) {
  const id = useId()
  const triggers = triggersOf(nodes)
  const [triggerId, setTriggerId] = useState(triggers[0]?.id ?? '')
  const trigger = triggers.find((t) => t.id === triggerId)
  const type = trigger?.data.spec.type ?? ''

  const [items, setItems] = useState<Record<string, string>>({})
  const [body, setBody] = useState('')
  const [query, setQuery] = useState('')
  const [picked, setPicked] = useState<string>() // a trade's key; none: give the item
  const [ownItem, setOwnItem] = useState(false)
  const [answers, setAnswers] = useState<Record<string, string>>({})
  const [problem, setProblem] = useState<string>()

  const test = useTestRun(workflowId)
  const questions = questionsOf(nodes)
  const agents = nodes.filter((n) => n.data.spec.type === localAgentType)

  const wallet = type === walletType && !ownItem
  const trades = useTestTrades(
    workflowId,
    definition,
    triggerId,
    JSON.stringify(trigger?.data.spec.params ?? {}),
    wallet,
  )

  const fields = trigger?.data.type?.items?.fields ?? []
  const itemText = items[triggerId] ?? JSON.stringify(itemTemplate(fields), null, 2)

  function request(): TestRunRequest | undefined {
    const req: TestRunRequest = { workflow: definition, trigger: triggerId }

    if (type === inboundType) {
      const b = parseJSON(body)
      if (b.error) return fail(`The body is not JSON: ${b.error}`)

      req.body = b.value
      req.query = parseQuery(query)
    } else if (wallet) {
      req.trade = picked ? { key: picked } : {}
    } else if (!needsNoItem(type)) {
      const it = parseJSON(itemText)
      if (it.error || it.value === undefined)
        return fail(`The item is not JSON: ${it.error ?? 'give one'}`)

      req.item = it.value
    }

    const given: Record<string, unknown> = {}

    for (const [node, text] of Object.entries(answers)) {
      if (!text) continue

      if (questions.some((q) => q.node.id === node)) {
        given[node] = text
        continue
      }

      const a = parseJSON(text)
      if (a.error) return fail(`The answer for ${node} is not JSON: ${a.error}`)
      if (a.value !== undefined) given[node] = a.value
    }

    if (Object.keys(given).length > 0) req.answers = given

    return req
  }

  function fail(message: string): undefined {
    setProblem(message)
    return undefined
  }

  function run() {
    setProblem(undefined)

    const req = request()
    if (!req) return

    test.mutate(req, {
      onSuccess: (e) => {
        onDone(e)
        onClose()

        if (e.status === 'succeeded') toast.success('Test run finished. Nothing real changed.')
        else toast.error(`Test run ${e.status}${e.error ? `: ${e.error}` : ''}`)
      },
    })
  }

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>Test run</DialogTitle>
          <DialogDescription>
            Runs this draft once, unsaved changes included, and changes nothing real. Orders go to a
            paper account made for the run. Messages, webhooks, dataset rows and requests other than
            GET are kept, not sent. A Wait ends at once.
          </DialogDescription>
        </DialogHeader>

        {unapplied && (
          <p role="status" className="text-sm text-amber-700 dark:text-amber-400">
            Your code is not applied: the test runs the canvas as it is.
          </p>
        )}

        {triggers.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            The workflow has no trigger to start from. Add one first.
          </p>
        ) : (
          <>
            <div className="flex flex-col gap-1">
              <Label htmlFor={`${id}-trigger`}>Start from</Label>
              <NativeSelect
                id={`${id}-trigger`}
                value={triggerId}
                onChange={(e) => {
                  setTriggerId(e.target.value)
                  setPicked(undefined)
                  setOwnItem(false)
                }}
              >
                {triggers.map((t) => (
                  <NativeSelectOption key={t.id} value={t.id}>
                    {nodeLabel(t)} ({t.id})
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </div>

            {needsNoItem(type) && (
              <p className="text-sm text-muted-foreground">
                It needs no item: it starts as if{' '}
                {type === 'trigger.manual' ? 'you ran it by hand' : 'its time had come'}.
              </p>
            )}

            {type === inboundType && (
              <>
                <div className="flex flex-col gap-1">
                  <Label htmlFor={`${id}-body`}>Body, as JSON</Label>
                  <Textarea
                    id={`${id}-body`}
                    rows={5}
                    className="font-mono text-xs"
                    placeholder='{"price": 0.42}'
                    value={body}
                    onChange={(e) => setBody(e.target.value)}
                  />
                </div>
                <div className="flex flex-col gap-1">
                  <Label htmlFor={`${id}-query`}>Query, a name=value a line</Label>
                  <Textarea
                    id={`${id}-query`}
                    rows={2}
                    className="font-mono text-xs"
                    value={query}
                    onChange={(e) => setQuery(e.target.value)}
                  />
                </div>
              </>
            )}

            {wallet && (
              <Trades
                trades={trades.data}
                error={trades.error}
                loading={trades.isLoading}
                picked={picked}
                onPick={setPicked}
              />
            )}

            {type === walletType && (
              <Button
                variant="link"
                size="sm"
                className="self-start px-0"
                onClick={() => setOwnItem(!ownItem)}
              >
                {ownItem ? 'Pick a recent trade instead' : 'Give the item yourself instead'}
              </Button>
            )}

            {!needsNoItem(type) && type !== inboundType && !wallet && (
              <div className="flex flex-col gap-1">
                <Label htmlFor={`${id}-item`}>The item it starts with, as JSON</Label>
                <p className="text-xs text-muted-foreground">
                  What the trigger would have emitted: one item, or a list of them.
                </p>
                <Textarea
                  id={`${id}-item`}
                  rows={10}
                  className="font-mono text-xs"
                  value={itemText}
                  onChange={(e) => setItems((all) => ({ ...all, [triggerId]: e.target.value }))}
                />
              </div>
            )}

            {(questions.length > 0 || agents.length > 0) && (
              <section className="flex flex-col gap-2 rounded-md border p-3">
                <h3 className="text-sm font-medium">Answers</h3>
                <p className="text-xs text-muted-foreground">
                  A test run asks no one. A node that asks with no answer here stops the run there.
                </p>

                {questions.map(({ node, options }) => (
                  <div key={node.id} className="flex flex-col gap-1">
                    <Label htmlFor={`${id}-answer-${node.id}`}>{nodeLabel(node)}</Label>
                    <NativeSelect
                      id={`${id}-answer-${node.id}`}
                      value={answers[node.id] ?? ''}
                      onChange={(e) => setAnswers((all) => ({ ...all, [node.id]: e.target.value }))}
                    >
                      <NativeSelectOption value="">No answer: stop there</NativeSelectOption>
                      {options.map((o) => (
                        <NativeSelectOption key={o} value={o}>
                          {o}
                        </NativeSelectOption>
                      ))}
                    </NativeSelect>
                  </div>
                ))}

                {agents.map((node) => (
                  <div key={node.id} className="flex flex-col gap-1">
                    <Label htmlFor={`${id}-answer-${node.id}`}>
                      {nodeLabel(node)}: what your agents would answer, as JSON
                    </Label>
                    <Textarea
                      id={`${id}-answer-${node.id}`}
                      rows={3}
                      className="font-mono text-xs"
                      placeholder='["an answer per item"], or one answer for all'
                      value={answers[node.id] ?? ''}
                      onChange={(e) => setAnswers((all) => ({ ...all, [node.id]: e.target.value }))}
                    />
                  </div>
                ))}
              </section>
            )}
          </>
        )}

        {problem && (
          <p role="alert" className="text-sm text-destructive">
            {problem}
          </p>
        )}
        {test.isError && <ErrorAlert error={test.error} />}

        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button disabled={test.isPending || triggers.length === 0} onClick={run}>
            {test.isPending ? 'Running…' : 'Run test'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

type TradesProps = {
  trades?: TestTrade[]
  error: unknown
  loading: boolean
  picked?: string
  onPick: (key: string | undefined) => void
}

/** The followed traders' recent trades, one to replay; none picked, the latest it would start on. */
function Trades({ trades, error, loading, picked, onPick }: TradesProps) {
  if (error) return <ErrorAlert error={error} title="Their trades could not be read" />
  if (loading) return <p className="text-sm text-muted-foreground">Reading their recent trades…</p>
  if (!trades || trades.length === 0)
    return (
      <p className="text-sm text-muted-foreground">
        The traders it follows have no recent trades. Give the item yourself instead.
      </p>
    )

  return (
    <fieldset className="flex flex-col gap-1">
      <legend className="mb-1 text-sm font-medium">A recent trade to replay</legend>
      <ul className="max-h-64 overflow-y-auto rounded-md border">
        {trades.map((t) => (
          <li key={t.key}>
            <label className="flex cursor-pointer items-start gap-2 px-3 py-1.5 text-sm hover:bg-muted">
              <input
                type="radio"
                name="test-trade"
                className="mt-1"
                checked={picked === t.key}
                onChange={() => onPick(t.key)}
              />
              <span className="flex min-w-0 flex-col">
                <span>
                  {t.traderLabel || shortAddress(t.trader)} {t.side === 'buy' ? 'bought' : 'sold'}{' '}
                  {formatShares(t.shares)} at {t.price} ({formatDollars(t.dollars)})
                </span>
                <span className="truncate text-xs text-muted-foreground">
                  {t.question ?? t.tokenId}
                  {t.outcome && `: ${t.outcome}`} · {formatDateTime(t.at)}
                </span>
                {t.skip && (
                  <span className="text-xs text-amber-700 dark:text-amber-400">
                    The trigger would have skipped it: {t.skip}.
                  </span>
                )}
              </span>
            </label>
          </li>
        ))}
      </ul>
      {picked && (
        <Button
          variant="link"
          size="sm"
          className="self-start px-0"
          onClick={() => onPick(undefined)}
        >
          Use the latest it would start on instead
        </Button>
      )}
    </fieldset>
  )
}
