import { describe, expect, it } from 'vitest'

import { align, formatElapsed } from './chart'

describe('chart', () => {
  it('puts lines with their own times on one axis', () => {
    expect(
      align([
        [
          { x: 10, y: 1 },
          { x: 30, y: 3 },
        ],
        [
          { x: 20, y: 2 },
          { x: 30, y: 4 },
        ],
      ]),
    ).toEqual([
      [10, 20, 30],
      [1, null, 3],
      [null, 2, 4],
    ])

    expect(align([[]])).toEqual([[], []])
  })

  it('says time since the start in days and hours', () => {
    expect(formatElapsed(0)).toBe('0h')
    expect(formatElapsed(5 * 3600)).toBe('5h')
    expect(formatElapsed(24 * 3600)).toBe('1d')
    expect(formatElapsed(50 * 3600)).toBe('2d 2h')
  })
})
