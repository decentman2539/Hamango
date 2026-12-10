export function routePage(raw: unknown, maximum = 100_000_000): number {
  const page = typeof raw === 'string' ? Number(raw) : NaN
  return Number.isSafeInteger(page) && page > 0 && page <= maximum ? page : 1
}
