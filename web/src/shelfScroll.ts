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
