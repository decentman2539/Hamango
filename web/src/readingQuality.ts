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

// Internet-wide estimates can be much slower than a local NAS. Prefer a
// recent transfer from this server, excluding cache hits and server wait.
function measuredSpeed(entries: PerformanceEntry[], since: number, initial = false) {
  let nearby = false
  for (let i = entries.length - 1; i >= 0; i--) {
    const e = entries[i] as PerformanceResourceTiming
    if (e.startTime < since || !e.name.startsWith(location.origin + '/') || !e.transferSize) continue
    if (!initial && (e.initiatorType !== 'img' || !e.name.includes('/pages/'))) continue
    if (e.encodedBodySize >= 65536 && e.transferSize >= e.encodedBodySize && e.responseStart > 0) {
      return e.encodedBodySize * 8 / (Math.max(1, e.responseEnd - e.responseStart) * 1000)
    }
    if (initial && e.requestStart > 0 && e.responseStart - e.requestStart < 20) nearby = true
  }
  // A cached bundle leaves only small API calls to distinguish a nearby server.
  return nearby ? Infinity : undefined
}

export function useReadingQuality(pageURL: Ref<string>) {
  const quality = ref<Quality>(savedQuality())
  watch(quality, value => {
    try { localStorage.setItem('reader.quality', value) } catch { /* Session only. */ }
  })
  const connection = (navigator as Navigator & {connection?: Connection}).connection
  const saveData = ref(!!connection?.saveData)
  const slow = ref(false)
  function update(speed?: number) {
    if (speed && speed <= 3) slow.value = true
    else if (speed && speed >= 5) slow.value = false
  }
  function estimate() {
    return ['slow-2g','2g','3g'].includes(connection?.effectiveType ?? '') ? 1 : connection?.downlink
  }
  let since = performance.now() - 30000
  update(measuredSpeed(performance.getEntriesByType('resource'), since, true) ?? estimate())
  function changed() {
    since = performance.now()
    saveData.value = !!connection?.saveData
    update(estimate())
  }
  connection?.addEventListener('change', changed)
  // Keep collecting after the browser's resource timing buffer fills up.
  const observer = typeof PerformanceObserver === 'undefined' ? undefined :
    new PerformanceObserver(list => update(measuredSpeed(list.getEntries(), since)))
  observer?.observe({entryTypes: ['resource']})
  onUnmounted(() => {
    connection?.removeEventListener('change', changed)
    observer?.disconnect()
  })
  const limited = computed(() => saveData.value || slow.value || quality.value === 'save')
  // Apply estimates on a turn, so a completed transfer never causes its own
  // replacement. A manual quality selection still takes effect immediately.
  const autoSave = ref(limited.value)
  watch([pageURL, quality], () => { autoSave.value = saveData.value || slow.value }, {flush:'sync'})
  const save = computed(() => quality.value === 'save' || (quality.value === 'auto' && autoSave.value))
  const prefetch = computed(() => !saveData.value && quality.value !== 'save' && (!slow.value || save.value))
  return {quality, save, limited, prefetch}
}
