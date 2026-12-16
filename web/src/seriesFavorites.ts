import {shallowReactive} from 'vue'
import type {FolderRef} from './CollectionData'

export type SeriesTarget = {id:string} | {folder:FolderRef}
export const seriesFavorites = '/api/me/series-favorites'
export function favoriteURL(target:SeriesTarget) {
  const params:Record<string,string> = 'folder' in target ? {libraryId:target.folder.libraryId, series:target.folder.series} : {id:target.id}
  return seriesFavorites + '/item?' + new URLSearchParams(params)
}
export const savingSeries = shallowReactive(new Map<string,Promise<Response>>())
export function waitForSeries() {
  return Promise.allSettled(savingSeries.values())
}
export async function setSeriesFavorite(url:string, enabled:boolean) {
  if (savingSeries.has(url)) throw Error()
  const request = fetch(url, {method: enabled ? 'PUT' : 'DELETE'})
  savingSeries.set(url,request)
  try {
    if (!(await request).ok) throw Error()
  } finally { savingSeries.delete(url) }
}
