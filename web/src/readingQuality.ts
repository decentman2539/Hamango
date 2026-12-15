import {computed, onUnmounted, ref, watch, type Ref} from 'vue'

type Quality = 'auto' | 'original' | 'save'
type Variant = 'original' | 'large' | 'save'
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
  saveData.value = !!connection.saveData
  const speed = connection.downlink
  const changed = speed && downlink
    ? speed >= 2 * downlink || downlink >= 2 * speed
    : effectiveType !== connection.effectiveType || speed !== downlink
  if (changed || medium !== connection.type) resetNetwork()
})

function validTransfer(e: PerformanceResourceTiming) {
  return e.name.startsWith(location.origin + '/') && !e.workerStart &&
    (e.responseStatus === undefined || e.responseStatus === 200) &&
    e.encodedBodySize > 0 && e.transferSize >= e.encodedBodySize &&
    e.responseStart > 0 && e.responseEnd > e.responseStart
}

function pageTransfer(e: PerformanceResourceTiming) {
  if (e.initiatorType !== 'img' || !e.name.startsWith(location.origin + '/api/books/')) return false
  const url = new URL(e.name)
  return /^\/api\/books\/[^/]+\/pages\/\d+$/.test(url.pathname) &&
    !url.searchParams.has('thumbnail') && !url.searchParams.has('warm')
}

type Transfer = {start:number; end:number; bytes:number}
function mbps(t:Transfer) {
  return t.bytes * 8 / ((t.end - t.start) * 1000)
}

// Keep a 10% margin around each boundary once a decision is established.
function variant(speed:number, previous?:Variant):Variant {
  const save = previous === 'save' ? 3.3 : previous ? 2.7 : 3
  const large = previous === 'original' ? 28.8 : previous ? 35.2 : 32
  return speed <= save ? 'save' : speed <= large ? 'large' : 'original'
}

type Decision = {quality:Variant; pending?:Variant}
function decide(speed:number, previous?:Decision):Decision {
  const quality = variant(speed, previous?.quality)
  if (!previous || quality === previous.quality || quality === previous.pending) return {quality}
  // Two independent downloads can agree on leaving an extreme without
  // agreeing on the other extreme. Only take the step both support.
  if (previous.pending && previous.quality !== 'large') {
    return quality === 'large' ? {quality} : {quality:'large', pending:quality}
  }
  return {quality:previous.quality, pending:quality}
}

export function useReadingQuality(pageURL: Ref<string>, largeBook: Ref<boolean>) {
  const quality = ref<Quality>(savedQuality())
  watch(quality, value => {
    try { localStorage.setItem('reader.quality', value) } catch { /* Session only. */ }
  })
  const measured = ref<Variant>()
  let group: Transfer | undefined
  let before: Decision | undefined
  let decision: Decision | undefined
  let script: Transfer | undefined

  function expire(now:number) {
    if (script && now - script.end > sampleLifetime) script = undefined
    if (!group || now - group.end <= sampleLifetime) return
    // Don't abandon a large book's prefetch just because the reader
    // paused. A single fresh transfer can now correct either variant.
    if (!largeBook.value) measured.value = undefined
    group = before = decision = undefined
  }
  function observe(entries:PerformanceEntry[], initial=false) {
    const now = performance.now()
    expire(now)
    const resources = entries as PerformanceResourceTiming[]
    for (const e of resources.sort((a,b) => a.responseEnd - b.responseEnd)) {
      if (e.startTime < networkStart.value || e.responseEnd < now - sampleLifetime ||
          e.encodedBodySize < 12 * 1024 || !validTransfer(e)) continue
      const asset = initial && e.name.startsWith(location.origin + '/assets/')
      if (!asset && !pageTransfer(e)) continue
      const transfer = {start:e.responseStart, end:e.responseEnd, bytes:e.encodedBodySize}
      if (transfer.bytes < 65536) {
        if (asset && e.initiatorType === 'script') script = transfer
        continue
      }
      // Parallel pages share bandwidth. Recompute one decision over the
      // combined bytes and time, even across separate observer callbacks.
      if (group && transfer.start < group.end) {
        group.start = Math.min(group.start, transfer.start)
        group.end = Math.max(group.end, transfer.end)
        group.bytes += transfer.bytes
      } else {
        before = decision
        group = transfer
      }
      decision = decide(mbps(group), before)
      measured.value = decision.quality
    }
  }
  observe(performance.getEntriesByType('resource'), true)
  const observer = typeof PerformanceObserver === 'undefined' ? undefined :
    new PerformanceObserver(list => observe(list.getEntries()))
  observer?.observe({entryTypes: ['resource']})
  onUnmounted(() => observer?.disconnect())

  // A small script is a weak hint only. Its body time excludes latency,
  // but short downloads can be noisy, so avoid the 32 Mbps boundary.
  function estimate():Variant {
    const speed = script && mbps(script)
    if (speed && speed > 32) return 'original'
    if (['slow-2g','2g','3g'].includes(connection?.effectiveType ?? '') ||
        (connection?.downlink || Infinity) <= 3) return 'save'
    if (largeBook.value && (speed ? speed < 16 : (connection?.downlink || Infinity) <= 6)) return 'large'
    return 'original'
  }
  const hint = ref(estimate())
  watch(networkStart, () => {
    group = before = decision = script = undefined
    measured.value = undefined
    hint.value = estimate()
  }, {flush:'sync'})
  const network = computed(() => saveData.value ? 'save' : measured.value ?? hint.value)
  const next = computed(() => quality.value === 'auto' ? network.value : quality.value)
  // Keep the displayed URL stable as samples arrive. Preload the same
  // variant that the next turn will use.
  const current = ref<Variant>(next.value)
  watch([pageURL, quality], () => {
    expire(performance.now())
    if (!measured.value) hint.value = estimate()
    current.value = next.value
  }, {flush:'sync'})
  const limited = computed(() => network.value !== 'original' || quality.value === 'save')
  const prefetch = computed(() => !saveData.value && quality.value !== 'save')
  return {quality, current, next, limited, prefetch}
}
