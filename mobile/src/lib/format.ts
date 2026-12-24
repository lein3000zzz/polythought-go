const dollarFormat = new Intl.NumberFormat('en-US', { style: 'currency', currency: 'USD' })
const shareFormat = new Intl.NumberFormat('en-US', { maximumFractionDigits: 2 })

/** $1,012.40, from a decimal's text. */
export function formatDollars(text: string): string {
  return dollarFormat.format(Number(text))
}

/** +$12.40 or −$1.20: a gain or a loss. */
export function formatProfit(text: string): string {
  const n = Number(text)
  const sign = n > 0 ? '+' : n < 0 ? '−' : ''

  return sign + dollarFormat.format(Math.abs(n))
}

/** How a screen reader says a gain or a loss: "up 12 dollars 40", not "+$12.40". */
export function spokenProfit(text: string): string {
  const n = Number(text)
  const amount = dollarFormat.format(Math.abs(n))

  if (n > 0) return `up ${amount}`
  if (n < 0) return `down ${amount}`
  return amount
}

/** 19.8 shares, as many decimals as there are, up to 2. */
export function formatShares(text: string): string {
  return shareFormat.format(Number(text))
}

/** 850 ms, 1.2 s, 2 min 5 s. */
export function formatDuration(ms: number): string {
  if (ms < 1000) return `${ms} ms`
  // Rounded first, so neither shows as 60 seconds.
  if (Math.round(ms / 100) < 600) return `${(ms / 1000).toFixed(1)} s`

  const whole = Math.round(ms / 1000)
  const minutes = Math.floor(whole / 60)
  const seconds = whole % 60

  return seconds > 0 ? `${minutes} min ${seconds} s` : `${minutes} min`
}

/** just now, 5 min ago, 3 h ago, 2 days ago. */
export function formatAgo(iso: string, now: number): string {
  const seconds = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000))

  if (seconds < 60) return 'just now'
  if (seconds < 3600) return `${Math.floor(seconds / 60)} min ago`
  if (seconds < 86_400) return `${Math.floor(seconds / 3600)} h ago`

  const days = Math.floor(seconds / 86_400)
  return days === 1 ? '1 day ago' : `${days} days ago`
}

const dateTime = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

export function formatDateTime(iso: string): string {
  return dateTime.format(new Date(iso))
}
