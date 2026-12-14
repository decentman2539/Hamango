import {computed} from 'vue'
import {useRoute, useRouter} from 'vue-router'
import {canOpenShelf} from './library'

export function useShelfReturn() {
  const route = useRoute(), router = useRouter()
  return computed(() => {
    const {shelf, list} = route.query
    if (typeof shelf !== 'string' || !shelf.startsWith('/') || shelf.startsWith('//')) return
    if (list !== undefined && (typeof list !== 'string' || !list)) return
    const target = router.resolve(shelf)
    if (target.meta.volumeShelf && target.query.readList === list && canOpenShelf(target.params.library)) return target.fullPath
  })
}

// Vue Router supplies the history entry's position before the shelf request finishes.
let pendingSearchEntry: number | undefined

export function deferSearchEntry(entry?: number) {
  pendingSearchEntry = entry
}

export function takeSearchEntry() {
  const entry = pendingSearchEntry
  pendingSearchEntry = undefined
  return entry
}

let pendingFocus: string | undefined

export function deferShelfFocus(hash?: string) {
  pendingFocus = hash
}

let pending: {path:string; shell:HTMLElement} | undefined

export function deferShelfScroll(path:string, position:{left:number; top:number}) {
  const shell = document.querySelector<HTMLElement>('.app-shell')
  if (!shell || shell.querySelector('main > p[role="alert"]')) return
  // Reserve the missing rows before the first paint. Otherwise the browser
  // clamps scrollY to zero until the list has enough content to scroll.
  pending = {path, shell}
  shell.style.minHeight = `calc(100dvh + ${position.top}px)`
  shell.style.overflowAnchor = 'none'
  window.scrollTo(position.left, position.top)
}

export function restoreShelfScroll(path:string) {
  // Don't overwrite a scroll the user made while waiting.
  if (pending?.path === path) clearShelfScroll()
}

export function clearShelfScroll() {
  if (!pending) return
  pending.shell.style.removeProperty('min-height')
  pending.shell.style.removeProperty('overflow-anchor')
  pending = undefined
}

// Store row positions per browser entry so a fresh visit starts at the first card.
export function historyPositions<T>() {
  const entries = new Map<string, T>()
  return {
    key: (path: string, position = window.history.state?.position) => JSON.stringify([position, path]),
    get: (key: string) => entries.get(key),
    save(key: string, value: T) {
      entries.delete(key)
      entries.set(key, value)
      if (entries.size > 20) entries.delete(entries.keys().next().value!)
    }
  }
}

export function rememberKeyboardLink(event: MouseEvent) {
  if (event.detail || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return
  const link = event.currentTarget as HTMLAnchorElement
  history.replaceState({...history.state, shelfFocus: link.hash}, '')
}

export function restoreKeyboardLink(container?: HTMLElement) {
  const hash = pendingFocus ?? history.state?.shelfFocus
  pendingFocus = undefined
  if (typeof hash !== 'string') return
  history.replaceState({...history.state, shelfFocus: null}, '')
  if (document.activeElement === document.body) {
    container?.querySelector<HTMLAnchorElement>(`a[href="${CSS.escape(hash)}"]`)?.focus({preventScroll:true})
  }
}
