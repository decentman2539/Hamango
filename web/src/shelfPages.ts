import {waitForLibraryProgress} from './readStatus'
import {waitForBookEdits} from './bookEdits'
import type {Book} from './library'

export type ShelfCard = Pick<Book,'id'|'libraryId'|'series'|'title'|'pages'|'modified'> & {source?:string}
export interface SeriesCard { libraryId:number; series:string; coverId:string; modified:string; volumes:number; bookId?:string; title?:string; pages?:number }
interface Page<T> { items:T[]; total:number; seriesTotal?:number; bookTotal?:number }

export class ShelfFilterError extends Error {}

function pageLoader<T>(endpoint:string) {
  const pages = new Map<string,{revision:string; page:Page<T>}>()
  return async (user:number, query:string, signal:AbortSignal):Promise<Page<T>> => {
    const params = new URLSearchParams(query)
    const sort = params.get('sort')
    if (params.has('state') || sort === 'read-asc' || sort === 'read-desc') {
      await waitForLibraryProgress()
    }
    await waitForBookEdits()
    signal.throwIfAborted()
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
    const response = await fetch(endpoint + '?' + query, {signal})
    if (response.status === 400) throw new ShelfFilterError((await response.text()).trim())
    if (!response.ok) throw Error('无法加载书架')
    const page: Page<T> = await response.json()
    const revision = response.headers.get('X-Shelf-Revision')
    if (revision && !signal.aborted) {
      pages.set(key,{revision,page})
      if (pages.size > 16) pages.delete(pages.keys().next().value!)
    }
    return page
  }
}

export const loadShelfPage = pageLoader<ShelfCard>('/api/shelf')
export const loadSeriesPage = pageLoader<SeriesCard>('/api/series')
