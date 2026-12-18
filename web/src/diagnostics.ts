type Kind = 'page' | 'thumbnail' | 'cover' | 'catalog'
const last = new Map<string,number>()
const slow = 1500

function category(src:string):Kind | undefined {
  if (!src.startsWith(location.origin + '/api/')) return
  const url = new URL(src)
  if (url.searchParams.has('warm')) return
  if (/^\/api\/books\/[^/]+\/pages\/\d+$/.test(url.pathname)) return url.searchParams.has('thumbnail') ? 'thumbnail' : 'page'
  if (url.pathname.endsWith('/cover')) return 'cover'
  if (/^\/api\/(shelf\/cards|series|dashboard|books|books\/[^/]+(?:\/(?:recommendations|ad-pages|ad-suggestions))?|me\/marks\/(favorite|later)|me\/series-favorites\/item|(?:work-series|manual-series|collections)(?:\/[^/]+)?)$/.test(url.pathname)) return 'catalog'
}

function report(kind:Kind, failed:boolean, ready:number, entry?:PerformanceResourceTiming) {
  const now = performance.now()
  const key = kind + failed
  if (now - (last.get(key) ?? -Infinity) < 15000) return
  last.set(key, now)
  // A memory/disk cache hit can carry the ID of an earlier response.
  const timing = entry?.transferSize ? entry.serverTiming?.find(t => t.name === 'hamango') : undefined
  const wait = entry?.responseStart ? Math.round(entry.responseStart - entry.startTime) : 0
  const transfer = entry?.responseStart ? Math.round(entry.responseEnd - entry.responseStart) : 0
  const body = JSON.stringify({kind,failed,ready:Math.round(ready),wait,transfer,
    requestId:timing?.description ?? '',server:Math.round(timing?.duration ?? 0)})
  void fetch('/api/me/diagnostics', {method:'POST',headers:{'Content-Type':'application/json'},
    body,referrerPolicy:'no-referrer'}).catch(() => {})
}

function latest(src:string, since:number) {
  const entry = performance.getEntriesByName(src, 'resource').at(-1) as PerformanceResourceTiming | undefined
  if (entry && entry.startTime >= since) return entry
}

// ComicPage times each current image through decode(), including spreads and PDF.
// Exclude idle time after prefetch and requests abandoned on a later turn.
export function pageReady(src:string, started:number, elapsed:number, failed:boolean) {
  if (!failed && elapsed < slow) return
  report('page',failed,elapsed,latest(src,started))
}

export function observeLoads() {
  if (typeof PerformanceObserver !== 'undefined') {
    new PerformanceObserver(list => {
      for (const entry of list.getEntries() as PerformanceResourceTiming[]) {
        if (entry.duration < slow || !entry.transferSize) continue
        const kind = category(entry.name)
        if (kind) report(kind,false,entry.duration,entry)
      }
    }).observe({entryTypes:['resource']})
  }
  window.addEventListener('error', e => {
    const el = e.target
    if (!(el instanceof HTMLImageElement) || !el.hasAttribute('src')) return
    const kind = category(el.src)
    if (!kind) return
    const entry = latest(el.src,performance.now()-60000)
    report(kind,true,entry?.duration ?? 0,entry)
  }, true)
}
