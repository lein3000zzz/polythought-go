import { describe, expect, it } from 'vitest'

import { itemTemplate, parseJSON, parseQuery } from './testRun'

describe('test run helpers', () => {
  it('fills in a trigger item with a value of each kind', () => {
    const now = new Date('2026-10-09T12:00:00Z')

    expect(
      itemTemplate(
        [
          {
            name: 'kind',
            kind: 'text',
            options: ['trade', 'quote'],
            nullable: false,
            optional: false,
          },
          { name: 'price', kind: 'decimal', nullable: false, optional: false },
          { name: 'fills', kind: 'number', nullable: false, optional: false },
          { name: 'at', kind: 'time', nullable: false, optional: false },
          { name: 'note', kind: 'text', nullable: true, optional: true },
          {
            name: 'trader',
            kind: 'object',
            nullable: false,
            optional: false,
            fields: [{ name: 'label', kind: 'text', nullable: false, optional: false }],
          },
        ],
        now,
      ),
    ).toEqual({
      kind: 'trade',
      price: '0',
      fills: 0,
      at: '2026-10-09T12:00:00.000Z',
      trader: { label: '' },
    })
  })

  it('reads a query a name=value a line', () => {
    expect(parseQuery('city = nyc\n\ntag=a\ntag=b\nflag')).toEqual({
      city: ['nyc'],
      tag: ['a', 'b'],
      flag: [''],
    })
  })

  it('says what is not JSON', () => {
    expect(parseJSON('')).toEqual({})
    expect(parseJSON('{"a":1}')).toEqual({ value: { a: 1 } })
    expect(parseJSON('{"a":').error).toBeDefined()
  })
})
