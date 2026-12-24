import { releasePage, updateTo } from './update'

describe('updateTo', () => {
  it.each([
    ['0.0.8', '0.0.7'],
    ['0.1.0', '0.0.99'],
    ['1.0.0', '0.9.9'],
    ['0.0.10', '0.0.9'],
    ['0.0.7', '0.0.7-rc.2'],
    ['0.0.7-rc.1', '0.0.7-beta.12'],
    ['0.0.7-beta.12', '0.0.7-beta.4'],
    ['0.0.7-alpha.1', '0.0.6'],
  ])('is %s for an app at %s, and nothing the other way or at the same', (newer, older) => {
    expect(updateTo(newer, older)).toBe(newer)
    expect(updateTo(older, newer)).toBeUndefined()
    expect(updateTo(newer, newer)).toBeUndefined()
  })

  it('says nothing for a development build, or what is not a version', () => {
    for (const other of ['dev', 'edge', '0.0.0-dev', '', '1.2', '9.9.9/../../x']) {
      expect(updateTo(other, '0.0.7')).toBeUndefined()
      expect(updateTo('0.0.7', other)).toBeUndefined()
    }
  })

  it('leads to the page of that version', () => {
    expect(releasePage('0.0.8')).toBe(
      'https://github.com/lein3000zzz/polythought-go/releases/tag/v0.0.8',
    )
  })
})
