import 'uplot/dist/uPlot.min.css'

import { useEffect, useMemo, useRef } from 'react'
import uPlot from 'uplot'

import { align, type ChartPoint, formatElapsed } from '@/lib/chart'
import { useTheme } from '@/lib/theme'

/** A line on the chart; a dashed one tells itself apart by more than its color. */
type ChartSeries = { label: string; points: ChartPoint[]; dashed?: boolean }

type Props = {
  /** What the chart is, as its accessible name. */
  label: string
  /** What it shows, said in words, for those who cannot see it. */
  summary: string
  series: ChartSeries[]
  /** time: x is a Unix time; elapsed: seconds since each line's start. */
  x: 'time' | 'elapsed'
  /** How a value reads: dollars, or a percent. */
  unit: 'dollars' | 'percent'
  /** A span of x to shade, such as the deepest drawdown. */
  band?: { from: number; to: number }
  height?: number
}

// Two series hues, validated for color blindness and against each theme's surface; the
// second line is dashed as well, so it is told apart by more than its color.
const colors = {
  light: {
    series: ['#257de0', '#f47230'],
    text: '#666666',
    grid: 'rgba(0, 0, 0, 0.08)',
    band: 'rgba(236, 70, 71, 0.10)',
  },
  dark: {
    series: ['#338ced', '#e76624'],
    text: '#9c9c9c',
    grid: 'rgba(255, 255, 255, 0.08)',
    band: 'rgba(235, 98, 99, 0.16)',
  },
}

const dollars = new Intl.NumberFormat(undefined, { style: 'currency', currency: 'USD' })

function formatValue(unit: Props['unit'], v: number): string {
  if (unit === 'percent') {
    return `${v.toLocaleString(undefined, { maximumFractionDigits: 2 })}%`
  }

  return dollars.format(v)
}

/**
 * Lines of equity over time, drawn with uPlot: hovering shows each line's value at that
 * time in the legend. Its colors follow the theme.
 */
export function EquityChart({ label, summary, series, x, unit, band, height = 260 }: Props) {
  const box = useRef<HTMLDivElement>(null)
  const { theme } = useTheme()

  const data = useMemo(() => align(series.map((s) => s.points)), [series])
  const lines = useMemo(() => series.map((s) => ({ label: s.label, dashed: s.dashed })), [series])
  const from = band?.from
  const to = band?.to

  useEffect(() => {
    const el = box.current
    if (!el || data[0].length === 0) return

    const c = colors[theme]
    const width = () => Math.max(el.clientWidth, 280)

    const shade = (u: uPlot) => {
      if (from === undefined || to === undefined) return

      const left = u.valToPos(from, 'x', true)
      const right = u.valToPos(to, 'x', true)

      u.ctx.save()
      u.ctx.fillStyle = c.band
      u.ctx.fillRect(left, u.bbox.top, Math.max(right - left, 1), u.bbox.height)
      u.ctx.restore()
    }

    const axis = {
      stroke: c.text,
      grid: { stroke: c.grid, width: 1 },
      ticks: { stroke: c.grid, width: 1 },
    }

    const plot = new uPlot(
      {
        width: width(),
        height,
        scales: { x: { time: x === 'time' } },
        cursor: { drag: { x: false, y: false } },
        series: [
          x === 'elapsed' ? { value: (_u, v) => (v == null ? '' : formatElapsed(v)) } : {},
          ...lines.map((l, i) => ({
            label: l.label,
            stroke: c.series[i % c.series.length],
            width: 2,
            dash: l.dashed ? [6, 4] : undefined,
            spanGaps: true,
            points: { show: false },
            value: (_u: uPlot, v: number | null) => (v == null ? '' : formatValue(unit, v)),
          })),
        ],
        axes: [
          {
            ...axis,
            values:
              x === 'elapsed'
                ? (_u: uPlot, splits: number[]) => splits.map(formatElapsed)
                : undefined,
          },
          {
            ...axis,
            size: 80,
            values: (_u: uPlot, splits: number[]) => splits.map((v) => formatValue(unit, v)),
          },
        ],
        hooks: { drawClear: [shade] },
      },
      data as uPlot.AlignedData,
      el,
    )

    const resize =
      typeof ResizeObserver === 'undefined'
        ? undefined
        : new ResizeObserver(() => plot.setSize({ width: width(), height }))
    resize?.observe(el)

    return () => {
      resize?.disconnect()
      plot.destroy()
    }
  }, [data, lines, theme, x, unit, from, to, height])

  return (
    <figure className="flex flex-col gap-2">
      <div ref={box} role="img" aria-label={`${label}. ${summary}`} className="w-full text-sm" />
      {data[0].length === 0 && <p className="text-sm text-muted-foreground">No points yet.</p>}
      <figcaption className="text-xs text-muted-foreground">{summary}</figcaption>
    </figure>
  )
}
