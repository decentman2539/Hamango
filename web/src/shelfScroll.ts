// Vue Router supplies the history entry's position before the shelf request finishes.
let pending: {path:string; left:number; top:number} | undefined

export function deferShelfScroll(path:string, position:{left:number; top:number}) {
  pending = {path, ...position}
}

export function restoreShelfScroll(path:string) {
  if (pending?.path !== path) return
  window.scrollTo(pending.left, pending.top)
  pending = undefined
}

export function clearShelfScroll() {
  pending = undefined
}

// Store row positions per browser entry so a fresh visit starts at the first card.
export function historyPositions<T>() {
  const entries = new Map<string, T>()
  return {
    key: (path: string) => JSON.stringify([window.history.state?.position, path]),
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
  const hash = history.state?.shelfFocus
  if (typeof hash !== 'string') return
  history.replaceState({...history.state, shelfFocus: null}, '')
  if (document.activeElement === document.body) {
    container?.querySelector<HTMLAnchorElement>(`a[href="${CSS.escape(hash)}"]`)?.focus({preventScroll:true})
  }
}
