import type { Schemas } from '@/api/client'
import { formatDuration } from '@/lib/format'

import { orderText, resultText } from './orderText'

type Order = Schemas['Order']
type Fill = Order['fills'][number]

const fill = (shares: string, dollars: string, more: Partial<Fill> = {}) =>
  ({ shares, dollars, fee: '0', ...more }) as Fill

const order = (more: Partial<Order>) =>
  ({
    side: 'buy',
    type: 'GTC',
    shares: '20',
    price: '0.535',
    status: 'open',
    fills: [],
    ...more,
  }) as Order

describe('orderText', () => {
  it('gives the price as a limit, to its last decimal', () => {
    expect(orderText(order({}))).toBe('Buy 20 shares at up to 0.535, GTC')
    expect(orderText(order({ side: 'sell', price: '0.001', type: 'FAK' }))).toBe(
      'Sell 20 shares at 0.001 or more, FAK',
    )
    expect(orderText(order({ shares: undefined, dollars: '5', type: 'FOK' }))).toBe(
      'Buy $5.00 at up to 0.535, FOK',
    )
  })

  it('does not take a settlement for a sale', () => {
    expect(orderText(order({ type: 'SETTLE', side: 'sell', price: '1' }))).toBe('Settled at 1')
  })
})

describe('resultText', () => {
  it('says what was filled and paid, without fills undone', () => {
    const fills = [
      fill('12', '6.36', { fee: '0.05' }),
      fill('8', '4.24'),
      fill('100', '53', { status: 'failed' }),
    ]
    expect(resultText(order({ status: 'filled', fills }))).toBe(
      'Filled: 20 shares for $10.60, $0.05 in fees',
    )
  })

  it('says what an order got before it ended, and why it ended', () => {
    expect(resultText(order({ status: 'canceled', fills: [fill('5', '2.65')] }))).toBe(
      'Cancelled: filled 5 shares for $2.65',
    )
    expect(resultText(order({ status: 'refused', reason: 'over the cap' }))).toBe(
      'Refused: over the cap',
    )
    expect(resultText(order({ queueAhead: '40' }))).toBe(
      'Resting: 40 shares ahead of it in the queue',
    )
    expect(resultText(order({}))).toBe('Resting')
  })

  it('says when trades are not final yet', () => {
    const fills = [fill('20', '10.6', { status: 'matched' as Fill['status'] })]
    expect(resultText(order({ status: 'filled', fills }))).toMatch(/, confirming on chain$/)
  })
})

describe('formatDuration', () => {
  it.each([
    [850, '850 ms'],
    [1200, '1.2 s'],
    [59_940, '59.9 s'],
    [59_960, '1 min'],
    [119_600, '2 min'],
    [125_000, '2 min 5 s'],
  ])('shows %i ms as %s', (ms, text) => expect(formatDuration(ms)).toBe(text))
})
