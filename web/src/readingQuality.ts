import {computed, onUnmounted, ref, watch, type Ref} from 'vue'

type Quality = 'auto' | 'original' | 'save'
interface Connection extends EventTarget {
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

// A low first-byte latency says little about throughput. Measure the body
// of a real page or an initial bundle, never a thumbnail, warmup or cache hit.
function transferSpeed(entry: PerformanceEntry, initial: boolean) {
  const e = entry as PerformanceResourceTiming
  if (!e.name.startsWith(location.origin + '/') || e.encodedBodySize < 65536 ||
      !e.transferSize || e.transferSize < e.encodedBodySize || e.responseStart <= 0 ||
      e.responseEnd <= e.responseStart) return
  const url = new URL(e.name)
  const page = e.initiatorType === 'img' && /^\/api\/books\/[^/]+\/pages\/\d+$/.test(url.pathname)
  if (!page && !(initial && url.pathname.startsWith('/assets/'))) return
  if (url.searchParams.has('thumbnail') || url.searchParams.has('warm')) return
  return e.encodedBodySize * 8 / ((e.responseEnd - e.responseStart) * 1000)
}

export function useReadingQuality(pageURL: Ref<string>) {
  const quality = ref<Quality>(savedQuality())
  watch(quality, value => {
    try { localStorage.setItem('reader.quality', value) } catch { /* Session only. */ }
  })
  const connection = (navigator as Navigator & {connection?: Connection}).connection
  const saveData = ref(!!connection?.saveData)
  function estimatedSlow() {
    return ['slow-2g','2g','3g'].includes(connection?.effectiveType ?? '') ||
      (connection?.downlink || Infinity) <= 3
  }
  const slow = ref(estimatedSlow())
  let since = performance.now() - sampleLifetime
  let confirmed = -Infinity
  let pending: {slow:boolean; end:number} | undefined
  function expire(now: number) {
    if (now - confirmed > sampleLifetime) slow.value = estimatedSlow()
  }
  function observe(entries: PerformanceEntry[], initial = false) {
    const now = performance.now()
    expire(now)
    for (const entry of entries) {
      const end = (entry as PerformanceResourceTiming).responseEnd
      if (entry.startTime < since || end < now - sampleLifetime || end <= confirmed) continue
      const speed = transferSpeed(entry, initial)
      if (!speed) continue
      const next = speed <= 3 ? true : speed >= 5 ? false : undefined
      // Establish the first measurement immediately. Changing an established
      // decision needs two consecutive, non-overlapping transfers.
      const first = initial && confirmed === -Infinity
      const repeated = pending && next === pending.slow &&
        now - pending.end <= sampleLifetime && entry.startTime >= pending.end
      if (next !== undefined && next !== slow.value && !first && !repeated) {
        pending = {slow:next, end}
        continue
      }
      pending = undefined
      if (next !== undefined) {
        slow.value = next
        confirmed = end
      }
    }
  }
  observe(performance.getEntriesByType('resource'), true)
  function changed() {
    since = performance.now()
    confirmed = -Infinity
    pending = undefined
    saveData.value = !!connection?.saveData
    slow.value = estimatedSlow()
  }
  connection?.addEventListener('change', changed)
  // Keep collecting after the browser's resource timing buffer fills up.
  const observer = typeof PerformanceObserver === 'undefined' ? undefined :
    new PerformanceObserver(list => observe(list.getEntries()))
  observer?.observe({entryTypes: ['resource']})
  onUnmounted(() => {
    connection?.removeEventListener('change', changed)
    observer?.disconnect()
  })
  const limited = computed(() => saveData.value || slow.value || quality.value === 'save')
  // Apply estimates on a turn, so a completed transfer never causes its own
  // replacement. A manual quality selection still takes effect immediately.
  const autoSave = ref(limited.value)
  watch([pageURL, quality], () => {
    expire(performance.now())
    autoSave.value = saveData.value || slow.value
  }, {flush:'sync'})
  const save = computed(() => quality.value === 'save' || (quality.value === 'auto' && autoSave.value))
  const prefetch = computed(() => !saveData.value && quality.value !== 'save' && (!slow.value || save.value))
  return {quality, save, limited, prefetch}
}
