import {waitForLibraryProgress} from './readStatus'
import {waitForBookEdits} from './bookEdits'
import type {Book} from './library'

export type ShelfCard = Pick<Book,'id'|'libraryId'|'series'|'title'|'pages'|'modified'> & {sortValue?:string; source?:string; completed?:boolean}
export interface SeriesCard { sortValue?:string; libraryId:string; series:string; coverId:string; modified:string; volumes:number; bookId?:string; title?:string; pages?:number; completed?:boolean }
interface Page<T> { items:T[]; total:number; seriesTotal?:number; bookTotal?:number }

export function seriesCounts(page:Page<SeriesCard>) {
  const series = page.seriesTotal ?? page.total
  return [series && series + ' 个系列', page.bookTotal && '散本 ' + page.bookTotal + ' 本'].filter(Boolean).join(' · ')
}

export class ShelfFilterError extends Error {}

function pageLoader<T>(endpoint:string) {
  const pages = new Map<string,{revision:string; page:Page<T>}>()
  return async (user:number, query:string, signal:AbortSignal):Promise<Page<T>> => {
    await waitForLibraryProgress()
    await waitForBookEdits()
    signal.throwIfAborted()
    const key = user + ':' + query
    const cached = pages.get(key)
    const response = await fetch(endpoint + '?' + query, {
      signal, headers: cached ? {'If-None-Match': cached.revision} : undefined
    })
    if (cached && response.status === 304) {
      pages.delete(key)
      pages.set(key,cached)
      return cached.page
    }
    if (response.status === 400) throw new ShelfFilterError((await response.text()).trim())
    if (!response.ok) throw Error('无法加载书架')
    const page: Page<T> = await response.json()
    const revision = response.headers.get('ETag')
    if (revision && !signal.aborted) {
      pages.delete(key)
      pages.set(key,{revision,page})
      if (pages.size > 16) pages.delete(pages.keys().next().value!)
    }
    return page
  }
}

export const loadShelfPage = pageLoader<ShelfCard>('/api/books')
export const loadSeriesPage = pageLoader<SeriesCard>('/api/series')

export function randomSeriesSort() {
  const [seed] = crypto.getRandomValues(new Uint32Array(1))
  return 'random-' + seed.toString(16).padStart(8, '0')
}
