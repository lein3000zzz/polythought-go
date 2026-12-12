import { generateKeyPairSync } from 'node:crypto'

import { expect, test, unique } from './fixtures'

// A phone connects by the code Settings, Devices shows, through the API as the app does,
// and is signed out from there: its token stops working at once.

/** A signing key as the app registers it: ECDSA P-256, SPKI DER, standard base64. */
function signingKey(): string {
  const { publicKey } = generateKeyPairSync('ec', { namedCurve: 'P-256' })
  return publicKey.export({ type: 'spki', format: 'der' }).toString('base64')
}

test('a phone connects by the code shown, and is revoked', async ({
  page,
  playwright,
  baseURL,
}) => {
  await page.goto('/settings/devices')
  await expect(page.getByRole('heading', { name: 'Devices' })).toBeVisible()

  await page.getByRole('button', { name: 'Connect a phone' }).click()

  const shown = page.getByTestId('pairing-code')
  await expect(shown).toHaveText(/^[0-9A-Z]{4}-[0-9A-Z]{4}-[0-9A-Z]{4}$/)
  await expect(
    page.getByRole('img', { name: 'QR code that connects a phone to your account' }),
  ).toBeVisible()
  const code = (await shown.textContent()) ?? ''

  // The app pairs with it, signed in as no one.
  const app = await playwright.request.newContext({ baseURL })
  const name = unique('Pixel')

  const paired = await app.post('/api/v1/devices/pair', {
    data: { code, name, platform: 'android', signingKey: signingKey() },
  })
  expect(paired.status(), await paired.text()).toBe(200)
  const { accessToken } = (await paired.json()) as { accessToken: string }
  expect(accessToken).toMatch(/^pd_/)

  const again = await app.post('/api/v1/devices/pair', {
    data: { code, name, platform: 'android', signingKey: signingKey() },
  })
  expect(again.status(), 'a code works once').toBe(400)

  const asPhone = { Authorization: `Bearer ${accessToken}` }
  expect((await app.get('/api/v1/me/devices', { headers: asPhone })).status()).toBe(200)

  // The page notices the phone.
  await expect(page.getByText(`${name} is connected`)).toBeVisible()
  await page.getByRole('button', { name: 'Done' }).click()

  const row = page.getByRole('row', { name: new RegExp(name) })
  await expect(row).toContainText('Android')

  await row.getByRole('button', { name: `Revoke ${name}` }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Revoke' }).click()
  await expect(page.getByText('Phone signed out')).toBeVisible()
  await expect(page.getByRole('row', { name: new RegExp(name) })).toHaveCount(0)

  expect((await app.get('/api/v1/me/devices', { headers: asPhone })).status(), 'signed out').toBe(
    401,
  )

  await app.dispose()
})
