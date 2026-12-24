/**
 * The phone's time zone, whose midnight starts today's figures; undefined, for UTC, where
 * the phone does not know it. Read anew each time, as the phone travels.
 */
export function phoneZone(): string | undefined {
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone
  return zone && zone !== 'Etc/Unknown' ? zone : undefined
}
