export function routePage(raw: unknown, maximum = 100_000_000): number {
  const page = typeof raw === 'string' ? Number(raw) : NaN
  return Number.isSafeInteger(page) && page > 0 && page <= maximum ? page : 1
}

// List requests have a stable parameter order and always include page.
// Ignore the page and grid capacity; keep the endpoint, repeated tags and sort order.
export function samePageSet(previous:string | undefined, current:string): boolean {
  if (!previous) return false
  const scope = (request:string) => request.replace(/(^|[?&])(page|pageSize)=\d+(?=&|$)/g, '$1$2=')
  return previous === current || scope(previous) === scope(current)
}
