/**
 * The browser's time zone, whose midnight today's figures start at; undefined, for UTC,
 * where the browser does not know it.
 */
export function browserZone(): string | undefined {
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone
  return zone && zone !== 'Etc/Unknown' ? zone : undefined
}
