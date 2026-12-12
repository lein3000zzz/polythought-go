import '@testing-library/jest-dom/vitest'
// Before the theme module, which looks for matchMedia as it loads.
import './media'

import { cleanup } from '@testing-library/react'
import { afterAll, afterEach, vi } from 'vitest'

import { setThemePreference } from '@/lib/theme'

import { FakeEventSource } from './eventSource'
import { setSystemDark } from './media'
import { server } from './server'

// Listen before the test file is imported: openapi-fetch keeps the fetch it finds when the
// API client module loads. Every request needs a handler, so a wrong path fails loudly.
server.listen({ onUnhandledFrame: 'error' })

globalThis.EventSource = FakeEventSource as unknown as typeof EventSource

// Monaco needs a real browser: code editors stay plain text here, which e2e tests go past,
// without a load to remount them mid-typing.
vi.mock('@/components/code/CodeEditor', async () => ({
  CodeEditor: (await import('@/components/code/PlainEditor')).PlainEditor,
}))
// uPlot draws on a canvas, which jsdom lacks: a chart here lists its lines' names and how
// many points each has, which tests can read.
vi.mock('uplot', () => ({
  default: class {
    list: HTMLElement

    constructor(
      opts: { series: { label?: string }[] },
      data: (number | null)[][],
      target: HTMLElement,
    ) {
      this.list = document.createElement('ul')
      this.list.setAttribute('aria-label', 'Chart lines')
      opts.series.slice(1).forEach((s, i) => {
        const item = document.createElement('li')
        item.textContent = `${s.label}: ${data[i + 1].filter((v) => v !== null).length} points`
        this.list.append(item)
      })
      target.append(this.list)
    }

    setSize() {}

    destroy() {
      this.list.remove()
    }
  },
}))
// Settings that take expressions stay their plain input, without a load to remount it.
vi.mock('@/components/code/ExpressionInput', () => ({
  ExpressionInput: ({ fallback }: { fallback: unknown }) => fallback,
}))

afterEach(() => {
  cleanup()
  server.resetHandlers()
  FakeEventSource.open = []
  localStorage.clear() // remembered layout and theme choices
  setThemePreference('system')
  setSystemDark(false)
})

afterAll(() => server.close())
