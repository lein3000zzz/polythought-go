/**
 * Server addresses and pairing links, read strictly: the app talks to an account's
 * server only at the origin read here, and signs requests naming that origin as the
 * server names its own (auth.StepUpOrigin): scheme://host, with :port only when it is
 * not the scheme's default, in lower case.
 */

export type Server = {
  /** https://polythought.example.com, with no path or slash at the end. */
  origin: string
  /** Its host, as shown to people: polythought.example.com, 192.168.1.20:3000. */
  host: string
  /** Plain http, to this phone or a private address, which people are warned of. */
  insecure: boolean
}

export type Parsed<T> = { ok: true; value: T } | { ok: false; error: string }

const fail = (error: string): { ok: false; error: string } => ({ ok: false, error })

export const httpWarning =
  'This server is reached over plain http. Anyone on the same network can read what the app ' +
  'sends, your password and tokens included. Use it only on a network you trust, or set the ' +
  'server up with https.'

const onlyAddress = 'Type the server address alone, such as https://polythought.example.com.'

/**
 * Reads a server address as people type it: polythought.example.com is taken as https.
 * Plain http is taken only to this phone or a private address.
 */
export function parseServerAddress(input: string): Parsed<Server> {
  const text = input.trim()
  if (text === '') return fail('Type the server address.')

  const withScheme = /^[a-z][a-z0-9+.-]*:\/\//i.test(text) ? text : `https://${text}`
  const m = /^([a-z][a-z0-9+.-]*):\/\/([^/?#]*)(\/*)$/i.exec(withScheme)
  if (!m) return fail(onlyAddress)

  const scheme = m[1]!.toLowerCase()
  const authority = m[2]!
  if (scheme !== 'https' && scheme !== 'http') {
    return fail('The address starts with https://.')
  }
  if (authority.includes('@')) return fail(onlyAddress)

  const hostPort = splitHostPort(authority)
  if (!hostPort) return fail('That is not a server address.')

  const { host, port } = hostPort
  const insecure = scheme === 'http'

  if (insecure && !isLocalOrPrivate(host)) {
    return fail(
      'Use https. Plain http is allowed only to this phone or a private address, such as ' +
        'http://192.168.1.20:3000.',
    )
  }

  const defaultPort = (scheme === 'https' && port === '443') || (scheme === 'http' && port === '80')
  const shown = port && !defaultPort ? `${host}:${port}` : host

  return { ok: true, value: { origin: `${scheme}://${shown}`, host: shown, insecure } }
}

/** Splits host[:port], checking each: a name, an IPv4 address, or an IPv6 one in brackets. */
function splitHostPort(authority: string): { host: string; port?: string } | undefined {
  const lower = authority.toLowerCase()

  const v6 = /^\[([0-9a-f:.]+)\](?::(\d{1,5}))?$/.exec(lower)
  if (v6) {
    if (!isIPv6(v6[1]!) || !validPort(v6[2])) return undefined
    return { host: `[${v6[1]}]`, port: v6[2] }
  }

  const m = /^([^:[\]]+)(?::(\d{1,5}))?$/.exec(lower)
  if (!m || !validPort(m[2])) return undefined

  const host = m[1]!
  if (!isIPv4(host) && !isHostname(host)) return undefined

  return { host, port: m[2] }
}

function validPort(port: string | undefined): boolean {
  if (port === undefined) return true
  const n = Number(port)
  return /^[1-9]\d*$/.test(port) && n <= 65535
}

function isHostname(host: string): boolean {
  if (host.length > 253) return false

  const labels = host.split('.')
  // Numbers alone, such as 1.2.3, are an address written wrongly, not a name.
  if (labels.every((l) => /^\d+$/.test(l))) return false

  return labels.every((l) => /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(l))
}

/** Four numbers 0 to 255, with no leading zeros, which some read as octal. */
function ipv4Parts(host: string): number[] | undefined {
  const parts = host.split('.')
  if (parts.length !== 4) return undefined
  if (!parts.every((p) => /^(0|[1-9]\d{0,2})$/.test(p))) return undefined

  const n = parts.map(Number)
  return n.every((x) => x <= 255) ? n : undefined
}

function isIPv4(host: string): boolean {
  return ipv4Parts(host) !== undefined
}

function isIPv6(addr: string): boolean {
  if (!/^[0-9a-f:.]+$/.test(addr) || !addr.includes(':')) return false
  // One :: at most, and no lone colon at either end.
  if (addr.includes(':::') || /^:[^:]/.test(addr) || /[^:]:$/.test(addr)) return false

  let groups = addr.split(':')
  // An IPv4 address at the end counts as two groups.
  const last = groups[groups.length - 1]!
  if (last.includes('.')) {
    if (!isIPv4(last)) return false
    groups = [...groups.slice(0, -1), '0', '0']
  }

  const gaps = addr.split('::').length - 1
  if (gaps > 1) return false
  if (gaps === 0 && groups.includes('')) return false

  const filled = groups.filter((g) => g !== '')
  if (!filled.every((g) => /^[0-9a-f]{1,4}$/.test(g))) return false

  return gaps === 1 ? filled.length < 8 : groups.length === 8
}

/**
 * This phone, or an address that only reaches a private network: loopback, the private
 * IPv4 ranges, link-local, the shared range carrier networks and Tailscale use
 * (100.64.0.0/10), and IPv6 unique local and link-local addresses. Names other than
 * localhost could point anywhere, so they need https.
 */
export function isLocalOrPrivate(host: string): boolean {
  const h = host.toLowerCase()
  if (h === 'localhost' || h.endsWith('.localhost')) return true

  const v4 = ipv4Parts(h)
  if (v4) return privateIPv4(v4)

  if (h.startsWith('[') && h.endsWith(']')) {
    const v6 = h.slice(1, -1)
    if (!isIPv6(v6)) return false
    if (v6 === '::1') return true

    const mapped = /^::ffff:(\d+\.\d+\.\d+\.\d+)$/.exec(v6)
    if (mapped) {
      const inner = ipv4Parts(mapped[1]!)
      return inner !== undefined && privateIPv4(inner)
    }

    const first = parseInt(v6.split(':')[0] || '0', 16)
    // fc00::/7, unique local; fe80::/10, link-local.
    return (first & 0xfe00) === 0xfc00 || (first & 0xffc0) === 0xfe80
  }

  return false
}

function privateIPv4([a, b]: number[]): boolean {
  if (a === undefined || b === undefined) return false

  return (
    a === 127 ||
    a === 10 ||
    (a === 172 && b >= 16 && b <= 31) ||
    (a === 192 && b === 168) ||
    (a === 169 && b === 254) ||
    (a === 100 && b >= 64 && b <= 127)
  )
}

/** Crockford's base32, as the server makes pairing codes: no I, L, O or U. */
const codeAlphabet = /^[0-9A-HJKMNP-TV-Z]{12}$/

/**
 * A pairing code as typed: in any case, with or without its dashes and spaces, and O, I
 * and L read as the digits they look like, as the server reads it.
 */
export function parsePairingCode(input: string): Parsed<string> {
  const code = input
    .toUpperCase()
    .replace(/[\s-]/g, '')
    .replace(/O/g, '0')
    .replace(/[IL]/g, '1')

  if (!codeAlphabet.test(code)) {
    return fail('A pairing code is 12 letters and digits, such as ABCD-EFGH-JKMN.')
  }

  return { ok: true, value: code }
}

/** A code in groups of four, as the browser shows it. */
export function groupCode(code: string): string {
  return code.replace(/(.{4})(?=.)/g, '$1-')
}

export type Pairing = { server: Server; code: string }

const notPairing =
  'That QR code is not a Polythought pairing code. Open Settings, Devices in a browser and ' +
  'scan the code it shows.'

/**
 * A pairing link, as the QR code in Settings, Devices has it:
 * polythought://pair?server=<address>&code=<code>, with exactly those two, each once,
 * the address with its scheme, and the code as the server made it.
 */
export function parsePairingLink(text: string): Parsed<Pairing> {
  const prefix = 'polythought://pair?'
  const trimmed = text.trim()
  if (trimmed.slice(0, prefix.length).toLowerCase() !== prefix) return fail(notPairing)

  const query = trimmed.slice(prefix.length)
  if (query.includes('#')) return fail(notPairing)

  const fields = new Map<string, string>()

  for (const part of query.split('&')) {
    const eq = part.indexOf('=')
    if (eq <= 0) return fail(notPairing)

    const key = part.slice(0, eq)
    if ((key !== 'server' && key !== 'code') || fields.has(key)) return fail(notPairing)

    let value: string
    try {
      value = decodeURIComponent(part.slice(eq + 1).replace(/\+/g, ' '))
    } catch {
      return fail(notPairing)
    }

    fields.set(key, value)
  }

  const address = fields.get('server')
  const code = fields.get('code')
  if (address === undefined || code === undefined) return fail(notPairing)

  // The server writes its address in full: one without a scheme is not its.
  if (!/^https?:\/\//i.test(address)) return fail(notPairing)

  const server = parseServerAddress(address)
  if (!server.ok) return server

  if (!codeAlphabet.test(code)) return fail(notPairing)

  return { ok: true, value: { server: server.value, code } }
}
