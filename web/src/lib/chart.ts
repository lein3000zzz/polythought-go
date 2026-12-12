/** A point of a line: x in seconds, a time or time since the start; y its value. */
export type ChartPoint = { x: number; y: number }

/** Seconds since the start, as days and hours: 3d, 12h, 2d 4h. */
export function formatElapsed(seconds: number): string {
  const hours = Math.round(seconds / 3600)
  const d = Math.floor(hours / 24)
  const h = hours % 24

  if (d === 0) return `${h}h`
  return h === 0 ? `${d}d` : `${d}d ${h}h`
}

/**
 * Lines with their own x values on one x axis, as uPlot takes them: every x once, in
 * order, and each line's value there, or null where it has none.
 */
export function align(series: ChartPoint[][]): (number | null)[][] {
  const xs = [...new Set(series.flatMap((s) => s.map((p) => p.x)))].sort((a, b) => a - b)

  return [
    xs,
    ...series.map((s) => {
      const at = new Map(s.map((p) => [p.x, p.y]))
      return xs.map((x) => at.get(x) ?? null)
    }),
  ]
}
