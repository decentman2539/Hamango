import {waitForLibraryProgress} from './readStatus'
import type {Book} from './library'

export type ShelfCard = Pick<Book,'id'|'libraryId'|'series'|'title'|'pages'|'modified'>
interface Page { items: ShelfCard[]; total: number }
const pages = new Map<string,{revision:string; page:Page}>()

export async function loadShelfPage(user:number, query:string, signal:AbortSignal): Promise<Page> {
  if (new URLSearchParams(query).has('state')) {
    await waitForLibraryProgress()
    signal.throwIfAborted()
  }
  const key = user + ':' + query
  const cached = pages.get(key)
  if (cached) {
    const check = await fetch('/api/shelf/revision?' + query, {signal})
    if (!check.ok) throw Error('无法验证书架')
    pages.delete(key)
    if (cached.revision === check.headers.get('X-Shelf-Revision')) {
      pages.set(key,cached)
      return cached.page
    }
  }
  const response = await fetch('/api/shelf?' + query, {signal})
  if (!response.ok) throw Error('无法加载书架')
  const page: Page = await response.json()
  const revision = response.headers.get('X-Shelf-Revision')
  if (revision && !signal.aborted) {
    pages.set(key,{revision,page})
    if (pages.size > 16) pages.delete(pages.keys().next().value!)
  }
  return page
}
