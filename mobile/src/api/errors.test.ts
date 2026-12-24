import { ApiError, errorMessage, NetworkError, SignedOutError } from './errors'

const apiError = (status: number, code: string, message = `server words for ${code}`) =>
  new ApiError(status, { error: { code, message } })

describe('errorMessage', () => {
  it('says plainly what a phone may not do', () => {
    expect(errorMessage(apiError(403, 'step_up_required'))).toBe(
      'This needs to be confirmed on this phone with your fingerprint or screen lock, which this ' +
        'version of the app cannot do yet. Do it in a browser.',
    )
    expect(errorMessage(apiError(403, 'browser_only'))).toBe(
      'This can only be done in a browser, signed in to Polythought.',
    )
  })

  it('keeps the server’s words for other errors, with a capital', () => {
    expect(errorMessage(apiError(401, 'invalid_credentials', 'wrong email or password'))).toBe(
      'Wrong email or password',
    )
  })

  it('says what went wrong when the answer was not the server’s', () => {
    expect(errorMessage(new ApiError(502, '<html>bad gateway</html>'))).toBe(
      'The server had a problem. Try again in a moment.',
    )
    expect(errorMessage(new NetworkError())).toBe(
      'Could not reach the server. Check your connection and try again.',
    )
    expect(errorMessage(new SignedOutError('copied'))).toMatch(/used twice/)
  })
})
