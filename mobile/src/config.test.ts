import { appVersion, versionCode } from '../app.config'

describe('versionCode', () => {
  it('grows with each release, its pre-releases first and in their order', () => {
    const inOrder = [
      '0.0.0-dev',
      '0.0.1-alpha.1',
      '0.0.1-alpha.32',
      '0.0.1-beta',
      '0.0.1-beta.4',
      '0.0.1-beta.32',
      '0.0.1-rc.1',
      '0.0.1-rc.12',
      '0.0.1',
      '0.0.2-beta.1',
      '0.1.0',
      '1.0.0',
      '1.2.3',
      '20.99.99',
    ]
    const codes = inOrder.map(versionCode)

    expect(codes).toEqual([...codes].sort((a, b) => a - b))
    expect(new Set(codes).size).toBe(codes.length)
    expect(Math.max(...codes)).toBeLessThan(2_100_000_000)
  })

  it.each(['1.2', '1.2.3-nightly.1', '1.2.3-beta.33', '1.2.3-beta4', '1.100.0'])(
    'stops the build for %s, which it cannot order',
    (v) => expect(() => versionCode(v)).toThrow(v),
  )

  it('takes the version of a tag', () => {
    expect(appVersion({ POLYTHOUGHT_APP_VERSION: 'v1.2.3-rc.1' })).toBe('1.2.3-rc.1')
    expect(appVersion({})).toBe('0.0.0-dev')
  })
})
