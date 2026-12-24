// Draws the app's icons from the web app's logo, web/public/favicon.svg: the full logo,
// and its mark alone for Android's adaptive icon and the splash screen. Run it with
// `pnpm icons` after the logo changes, and commit what it writes to assets/.
import { readFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'

import sharp from 'sharp'

const root = fileURLToPath(new URL('..', import.meta.url))
const logo = await readFile(new URL('../../web/public/favicon.svg', import.meta.url), 'utf8')

// The logo is a 32 by 32 dark square with rounded corners, and the mark on it in white.
const square = /<rect\b[^>]*\/>/
if (!square.test(logo)) throw new Error('favicon.svg has no <rect> background to take off')

const inner = logo.replace(/^[\s\S]*?<svg\b[^>]*>/, '').replace(/<\/svg>\s*$/, '')
const mark = inner.replace(square, '')
const white = '#fafafa'
const dark = '#171717'

// The mark centred on a canvas of `size` units, `scale` units to each of the logo's.
function markOn(size, scale, colour) {
  const shapes = mark.replaceAll(white, colour)
  const c = size / 2

  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${size} ${size}">
  <g transform="translate(${c} ${c}) scale(${scale}) translate(-16 -16)">${shapes}</g>
</svg>`
}

async function draw(svg, file, pixels) {
  await sharp(Buffer.from(svg), { density: 600 })
    .resize(pixels, pixels)
    .png({ compressionLevel: 9 })
    .toFile(`${root}assets/${file}`)
  // oxlint-disable-next-line no-console -- a script says what it did
  console.log(`wrote assets/${file}`)
}

// The full logo, as the launcher shows where it takes no adaptive icon.
await draw(logo, 'icon.png', 1024)

// An adaptive icon is 108 units square, of which a launcher may show only the circle 66
// across in the middle. The mark reaches 12 of the logo's units from its centre: at 2.5
// units to each of the logo's, that is 30, inside the circle's 33.
await draw(markOn(108, 2.5, white), 'adaptive-icon.png', 1024)
// Themed icons: Android tints the mark's shape itself.
await draw(markOn(108, 2.5, white), 'adaptive-icon-monochrome.png', 1024)

// The splash screen's mark, dark on the light theme's white and light on the dark one's.
await draw(markOn(32, 1, dark), 'splash.png', 512)
await draw(markOn(32, 1, white), 'splash-dark.png', 512)
