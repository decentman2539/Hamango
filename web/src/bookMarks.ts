import {Bookmark, Heart} from '@lucide/vue'
import {shallowReactive} from 'vue'

export const marks = {
  favorite: {title:'我的收藏', action:'收藏', remove:'取消收藏', active:'已收藏', icon:Heart},
  later: {title:'稍后阅读', action:'稍后阅读', remove:'移出稍后阅读', active:'已加入', icon:Bookmark},
} as const
export type MarkKind = keyof typeof marks
export const markKinds = Object.keys(marks) as MarkKind[]

// A fast return from details may beat the write. Wait only on the affected
// kind or book, without refetching the whole catalog or caching user state.
const writes = shallowReactive(new Map<string, Promise<void>>())
export function isSaving(kind:MarkKind, id:string) {
  return writes.has(kind + ':' + id)
}
export async function waitForMarks(kind?:MarkKind, id?:string) {
  const requests = new Set<Promise<void>>()
  for (const [key, request] of writes) {
    if (kind && !key.startsWith(kind + ':')) continue
    if (id && !key.endsWith(':' + id)) continue
    requests.add(request)
  }
  if (requests.size) await Promise.allSettled(requests)
}

export async function setMark(kind:MarkKind, target:string|string[], enabled=true) {
  const ids = typeof target === 'string' ? [target] : target
  if (ids.some(id => isSaving(kind,id))) throw Error('正在保存，请稍后重试')
  const url = '/api/me/marks/' + kind
  const sent = typeof target === 'string'
    ? fetch(url + '/' + encodeURIComponent(target), {method:enabled?'PUT':'DELETE'})
    : fetch(url, {method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify({books:target})})
  const request = sent.then(response => {
    if (!response.ok) throw Error('无法更新' + marks[kind].title)
  })
  for (const id of ids) writes.set(kind + ':' + id,request)
  try { await request }
  finally { for (const id of ids) writes.delete(kind + ':' + id) }
}
