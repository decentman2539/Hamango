import {computed, onUnmounted, ref, watch, type Ref} from 'vue'

type Quality = 'auto' | 'original' | 'save'
type Variant = Exclude<Quality,'auto'>
interface Connection extends EventTarget {
  type?: string
  effectiveType?: string
  downlink?: number
  saveData?: boolean
}

function savedQuality(): Quality {
  try {
    const value = localStorage.getItem('reader.quality')
    if (value === 'save' || value === 'original') return value
  } catch { /* Storage can be disabled. */ }
  return 'auto'
}

const sampleLifetime = 30000
const connection = (navigator as Navigator & {connection?: Connection}).connection
const saveData = ref(!!connection?.saveData)
const networkStart = ref(0)
let downlink = connection?.downlink
let medium = connection?.type
let effectiveType = connection?.effectiveType

// The timing buffer belongs to the document. Remember a switch even if
// the reader was closed, so reopening it cannot replay the old connection.
function resetNetwork() {
  downlink = connection?.downlink
  medium = connection?.type
  effectiveType = connection?.effectiveType
  saveData.value = !!connection?.saveData
  networkStart.value = performance.now()
}
window.addEventListener('online', resetNetwork)
connection?.addEventListener('change', () => {
  const speed = connection.downlink
  const changed = speed && downlink
    ? speed >= 2 * downlink || downlink >= 2 * speed
    : effectiveType !== connection.effectiveType || speed !== downlink
  if (changed || medium !== connection.type || saveData.value !== !!connection.saveData) resetNetwork()
})

function validTransfer(e: PerformanceResourceTiming) {
  return e.name.startsWith(location.origin + '/') && !e.workerStart &&
    (e.responseStatus === undefined || e.responseStatus === 200) &&
    e.encodedBodySize > 0 && e.transferSize >= e.encodedBodySize &&
    e.responseStart > 0 && e.responseEnd > e.responseStart
}

function pageTransfer(e: PerformanceResourceTiming) {
  if (e.initiatorType !== 'img' || !e.name.startsWith(location.origin + '/api/books/')) return
  const url = new URL(e.name)
  if (!/^\/api\/books\/[^/]+\/pages\/\d+$/.test(url.pathname) ||
      url.searchParams.has('thumbnail') || url.searchParams.has('warm')) return
  const variant = url.searchParams.get('quality') === 'save' ? 'save' : 'original'
  url.searchParams.delete('quality')
  return {path:url.pathname + url.search, variant} as const
}

type Transfer = {start:number; end:number; bytes:number}
function mbps(t:Transfer) {
  return t.bytes * 8 / ((t.end - t.start) * 1000)
}

export function useReadingQuality(pageURL: Ref<string>) {
  const quality = ref<Quality>(savedQuality())
  watch(quality, value => {
    try { localStorage.setItem('reader.quality', value) } catch { /* Session only. */ }
  })
  // Start with a reduced page. Only two independent, fast page transfers
  // qualify for originals. Neither scripts nor connection hints count.
  const fast = ref(0)
  const slow = ref(false)
  let group: Transfer | undefined
  let downloaded: ReturnType<typeof pageTransfer>
  let before = 0
  function reset() {
    group = undefined
    downloaded = undefined
    fast.value = before = 0
    slow.value = false
  }
  function expire(now:number) {
    if (group && now - group.end > sampleLifetime) reset()
  }
  function observe(entries:PerformanceEntry[]) {
    const now = performance.now()
    expire(now)
    const resources = entries as PerformanceResourceTiming[]
    for (const e of resources.sort((a,b) => a.responseEnd - b.responseEnd)) {
      if (saveData.value || e.startTime < networkStart.value || e.responseEnd < now - sampleLifetime ||
          e.encodedBodySize < 65536 || !validTransfer(e)) continue
      const page = pageTransfer(e)
      if (!page) continue
      downloaded = page
      // Parallel downloads share the link. Re-evaluate the same sample
      // when a second page completes, even in another observer callback.
      if (group && e.responseStart < group.end) {
        group.start = Math.min(group.start, e.responseStart)
        group.end = Math.max(group.end, e.responseEnd)
        group.bytes += e.encodedBodySize
      } else {
        before = fast.value
        group = {start:e.responseStart, end:e.responseEnd, bytes:e.encodedBodySize}
      }
      const speed = mbps(group)
      // Allow 10% jitter once promoted, but one slow page is enough to
      // drop back. Never count time waiting for the first byte as bandwidth.
      slow.value = speed < 28.8 || group.end - group.start >= 3000
      const qualifies = !slow.value && (speed >= 32 || before === 2)
      fast.value = qualifies ? Math.min(2,before+1) : 0
    }
  }
  observe(performance.getEntriesByType('resource'))
  downloaded = undefined
  const observer = typeof PerformanceObserver === 'undefined' ? undefined :
    new PerformanceObserver(list => observe(list.getEntries()))
  observer?.observe({entryTypes: ['resource']})
  onUnmounted(() => observer?.disconnect())
  watch(networkStart, reset, {flush:'sync'})
  const network = computed(() => !saveData.value && fast.value === 2 ? 'original' : 'save')
  const next = computed(() => quality.value === 'auto' ? network.value : quality.value)
  // Keep the displayed URL stable as samples arrive. Preload the same
  // variant that the next turn will use.
  const current = ref<Variant>(next.value)
  watch([pageURL, quality], ([url, mode], [, previousMode]) => {
    expire(performance.now())
    // The prefetch itself can change the estimate. Keep its exact URL
    // for this turn, then use the new decision for the following page.
    current.value = mode === 'auto' && mode === previousMode && downloaded?.path === url
      ? downloaded.variant : next.value
    downloaded = undefined
  }, {flush:'sync'})
  // Do not stall strip layout calibration just because the first pages
  // were too small to measure. Hints may limit background work only.
  const limited = computed(() => saveData.value || quality.value === 'save' || slow.value ||
    (fast.value === 0 && (['slow-2g','2g','3g'].includes(connection?.effectiveType ?? '') ||
      (connection?.downlink || Infinity) <= 3)))
  const prefetch = computed(() => !saveData.value && quality.value !== 'save')
  return {quality, current, next, limited, prefetch}
}
