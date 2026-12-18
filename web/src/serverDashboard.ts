import {onMounted, onUnmounted, ref, shallowRef} from 'vue'
import {dayQuery} from './activityTime'
import {user, accountError, connectionError} from './session'
import {libraries, load, type CacheStatus, type ScanJob} from './library'

export interface LibraryStats {
  id: string
  name: string
  path: string
  bytes: number
  books: number
  series: number
  pages: number
}
export interface Traffic {
  bucketMinutes:number
  ended:number
  minutes: {started:number; count:number; failed:number}[]
  routes: {
    route:string; count:number; avgMs:number; maxMs:number; bytes:number
    failed:number; rejected:number; canceled:number; slow:number
    latencySamples:number; p95Ms:number; p99Ms:number; canceledSamples:number; slowCanceled:number
  }[]
}
export interface ProcessStats {
  uptimeSeconds: number
  goroutines: number
  heapBytes: number
  samples: {at:number; cpuPercent?:number; rssBytes?:number}[]
  memory: {source:'smaps'; anonymousBytes:number; executableBytes:number; mappedBytes:number}
    | {source:'smaps_rollup'|'statm'|'unavailable'}
}
export interface IndexMemory {catalogBytes:number; tagBytes:number; recommendationBytes:number}
export interface MemoryCache {cardBytes:number; pageBytes:number; archiveBytes:number}
export type ServerTask = Omit<ScanJob, 'report'> & {issues:number}
interface Dashboard {
  updated: number
  libraries: LibraryStats[]
  tasks: ServerTask[]
  cache: CacheStatus
  indexes: IndexMemory
  memoryCache: MemoryCache
  process: ProcessStats
  traffic: Traffic
}

export function useServerDashboard() {
  const data = shallowRef<Dashboard>()
  const busy = ref(false), auto = ref(true), error = ref('')
  const owner = user.value
  const request = new AbortController()
  let timer: ReturnType<typeof setTimeout> | undefined

  const period = ref('30m')
  function refresh() { return loadSnapshot(period.value) }
  async function loadSnapshot(next:string) {
    clearTimeout(timer)
    if (!owner?.admin || owner !== user.value || busy.value || document.hidden || request.signal.aborted) return
    busy.value = true
    try {
      const query = next === '30m' ? '' : next === '24h' ? '?window=24h' : '?'+dayQuery(next)
      const response = await fetch('/api/admin/dashboard'+query, {signal: request.signal})
      if (!response.ok) {
        if (response.status === 401 || response.status === 403) {
          data.value = undefined
          auto.value = false
        }
        error.value = await accountError(response) || '无法读取看板'
        return
      }
      const snapshot: Dashboard = await response.json()
      if (request.signal.aborted || owner !== user.value) return
      // Keep shelf links usable after another session added or renamed a library.
      const sources = libraries.value
      if (sources.length !== snapshot.libraries.length ||
          snapshot.libraries.some((l,i) => l.id !== sources[i].id || l.name !== sources[i].name)) {
        if (!await load(request.signal)) {
          error.value = '无法同步书库'
          return
        }
      }
      if (!request.signal.aborted && owner === user.value) {
        data.value = snapshot
        period.value = next
        error.value = ''
      }
    } catch (cause) {
      if (!request.signal.aborted) error.value = cause instanceof TypeError ? connectionError : '无法读取看板'
    } finally {
      busy.value = false
      if (auto.value && !document.hidden && !request.signal.aborted) timer = setTimeout(refresh, 10000)
    }
  }
  function resume() {
    clearTimeout(timer)
    if (auto.value && !document.hidden) void refresh()
  }
  function toggle() {
    auto.value = !auto.value
    resume()
  }
  onMounted(() => {
    document.addEventListener('visibilitychange', resume)
    resume()
  })
  onUnmounted(() => {
    document.removeEventListener('visibilitychange', resume)
    clearTimeout(timer)
    request.abort()
  })
  return {data, busy, auto, error, refresh, toggle, period, loadSnapshot}
}

export const number = (n: number) => n.toLocaleString('zh-CN')
export const clock = (ms: number) => new Date(ms).toLocaleTimeString('zh-CN', {hour12:false})
export function share(n:number) {
  return n > 0 && n < .1 ? '<0.1%' : n < 100 && n > 99.9 ? '>99.9%' : Number(n.toFixed(1))+'%'
}
export function elapsed(seconds: number) {
  if (seconds < 60) return Math.floor(seconds) + ' 秒'
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return minutes + ' 分钟'
  const hours = Math.floor(minutes / 60)
  return hours < 24 ? hours + ' 小时 ' + minutes % 60 + ' 分' : Math.floor(hours / 24) + ' 天 ' + hours % 24 + ' 小时'
}
