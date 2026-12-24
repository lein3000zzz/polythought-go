import {
  groupCode,
  isLocalOrPrivate,
  parsePairingCode,
  parsePairingLink,
  parseServerAddress,
  type Parsed,
} from './server'

function value<T>(p: Parsed<T>): T {
  if (!p.ok) throw new Error(`expected it to parse, got: ${p.error}`)
  return p.value
}

describe('parseServerAddress', () => {
  it.each([
    ['polythought.example.com', 'https://polythought.example.com'],
    ['  https://Polythought.Example.com/ ', 'https://polythought.example.com'],
    ['https://polythought.example.com:443', 'https://polythought.example.com'],
    ['https://polythought.example.com:8443', 'https://polythought.example.com:8443'],
    ['HTTP://192.168.1.20:3000', 'http://192.168.1.20:3000'],
    ['http://localhost', 'http://localhost'],
    ['http://localhost:80', 'http://localhost'],
    ['http://10.0.2.2:3000', 'http://10.0.2.2:3000'],
    ['http://[::1]:3000', 'http://[::1]:3000'],
    ['https://[2001:db8::1]', 'https://[2001:db8::1]'],
  ])('reads %j as %s, as the server names its origin', (input, origin) => {
    expect(value(parseServerAddress(input)).origin).toBe(origin)
  })

  it('takes plain http only to this phone or a private address, and says so', () => {
    for (const ok of [
      'http://127.0.0.1',
      'http://172.16.0.5',
      'http://172.31.255.1',
      'http://192.168.0.1',
      'http://169.254.10.10',
      'http://100.100.1.2',
      'http://[fd12:3456::1]',
      'http://[fe80::1]',
      'http://[::ffff:192.168.1.1]',
      'http://dev.localhost:8080',
    ]) {
      expect(value(parseServerAddress(ok)).insecure).toBe(true)
    }

    for (const refused of [
      'http://polythought.example.com',
      'http://8.8.8.8',
      'http://172.32.0.1',
      'http://100.128.0.1',
      'http://[2001:db8::1]',
      'http://[::ffff:8.8.8.8]',
      'http://nas.local',
    ]) {
      expect(parseServerAddress(refused)).toEqual({
        ok: false,
        error: expect.stringMatching(/^Use https/),
      })
    }

    expect(value(parseServerAddress('https://polythought.example.com')).insecure).toBe(false)
  })

  it.each([
    '',
    'ftp://polythought.example.com',
    'https://polythought.example.com/app',
    'https://polythought.example.com/?a=1',
    'https://polythought.example.com#x',
    'https://user:pw@polythought.example.com',
    'https://polythought.example.com:0',
    'https://polythought.example.com:65536',
    'https://polythought.example.com:08443',
    'https://polythought .example.com',
    'https://-bad.example.com',
    'https://exämple.com',
    'https://1.2.3',
    'https://256.1.1.1',
    'https://01.2.3.4',
    'https://[1:::2]',
    'https://[:1:2:3:4:5:6:7]',
    'https://[1::2::3]',
    'https://[12345::1]',
  ])('refuses %j', (input) => {
    expect(parseServerAddress(input).ok).toBe(false)
  })
})

describe('isLocalOrPrivate', () => {
  it('knows no name but localhost', () => {
    expect(isLocalOrPrivate('localhost')).toBe(true)
    expect(isLocalOrPrivate('router.lan')).toBe(false)
  })
})

describe('parsePairingCode', () => {
  it('reads a code as typed, as the server does', () => {
    expect(value(parsePairingCode('abcd-efgh-jkmn'))).toBe('ABCDEFGHJKMN')
    expect(value(parsePairingCode(' ABCD EFGH JKMN '))).toBe('ABCDEFGHJKMN')
    // O, I and L are the digits they look like.
    expect(value(parsePairingCode('oil0-ABCD-EFGH'))).toBe('0110ABCDEFGH')
  })

  it('refuses what is not 12 of its letters and digits', () => {
    expect(parsePairingCode('ABCD-EFGH-JKM').ok).toBe(false)
    expect(parsePairingCode('ABCD-EFGH-JKMNP').ok).toBe(false)
    expect(parsePairingCode('ABCD-EFGH-JKMU').ok).toBe(false)
    expect(parsePairingCode('ABCD_EFGH_JKMN').ok).toBe(false)
  })

  it('groups a code in fours', () => {
    expect(groupCode('ABCDEFGHJKMN')).toBe('ABCD-EFGH-JKMN')
  })
})

describe('parsePairingLink', () => {
  const link = (query: string) => `polythought://pair?${query}`
  const server = encodeURIComponent('https://polythought.example.com')

  it('reads the link the server makes', () => {
    // As Go's url.QueryEscape writes it.
    const p = value(parsePairingLink(link(`server=${server}&code=ABCDEFGHJKMN`)))
    expect(p.server.origin).toBe('https://polythought.example.com')
    expect(p.code).toBe('ABCDEFGHJKMN')

    const swapped = value(parsePairingLink(link(`code=ABCDEFGHJKMN&server=${server}`)))
    expect(swapped.server.origin).toBe('https://polythought.example.com')
  })

  it('reads one to a private address over http, which the server says it is', () => {
    const p = value(
      parsePairingLink(
        link(`server=${encodeURIComponent('http://192.168.1.20:3000')}&code=ABCDEFGHJKMN`),
      ),
    )
    expect(p.server.insecure).toBe(true)
  })

  it.each([
    ['another scheme', `https://pair?server=${server}&code=ABCDEFGHJKMN`],
    ['another action', `polythought://login?server=${server}&code=ABCDEFGHJKMN`],
    ['no code', link(`server=${server}`)],
    ['no server', link('code=ABCDEFGHJKMN')],
    ['a field twice', link(`server=${server}&server=${server}&code=ABCDEFGHJKMN`)],
    ['another field', link(`server=${server}&code=ABCDEFGHJKMN&next=x`)],
    ['an empty part', link(`server=${server}&&code=ABCDEFGHJKMN`)],
    ['a fragment', link(`server=${server}&code=ABCDEFGHJKMN#x`)],
    ['bad escapes', link(`server=%E0%A4%A&code=ABCDEFGHJKMN`)],
    ['a server with no scheme', link('server=polythought.example.com&code=ABCDEFGHJKMN')],
    ['a public server over http', link(`server=${encodeURIComponent('http://8.8.8.8')}&code=X`)],
    ['a server with a path', link(`server=${encodeURIComponent('https://x.com/a')}&code=X`)],
    ['a code with dashes', link(`server=${server}&code=ABCD-EFGH-JKMN`)],
    ['a code in lower case', link(`server=${server}&code=abcdefghjkmn`)],
    ['a short code', link(`server=${server}&code=ABCDEFGHJKM`)],
    ['plain text', 'hello'],
  ])('refuses %s', (_, text) => {
    expect(parsePairingLink(text).ok).toBe(false)
  })
})
