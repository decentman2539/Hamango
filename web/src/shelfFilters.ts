import type {LocationQuery, RouteParams} from 'vue-router'
import {waitForBookEdits} from './bookEdits'

const singleFilters = ['format', 'writer', 'publisher', 'language', 'ageRating', 'complete', 'collection', 'readList'] as const
const multipleFilters = ['tag', 'excludeTag', 'state', 'seriesStatus', 'releaseYear', 'genre', 'creator'] as const
const filterKeys = [...singleFilters, ...multipleFilters]

export function filterValues(query: LocationQuery, key: typeof multipleFilters[number]) {
  return [query[key]].flat().filter((value): value is string => typeof value === 'string')
}

export function toggleTag(query: LocationQuery, key: 'tag'|'excludeTag', value: string) {
  const current = filterValues(query, key)
  const opposite = key === 'tag' ? 'excludeTag' : 'tag'
  const remove = current.includes(value)
  return {
    ...query, page: undefined, volumePage: undefined, seriesPage: undefined,
    [key]: remove ? current.filter(name => name !== value) : [...current, value],
    [opposite]: remove ? query[opposite] : filterValues(query, opposite).filter(name => name !== value),
  }
}

export function tagScope(params: RouteParams) {
  const scope = new URLSearchParams()
  if (typeof params.library === 'string') scope.set('library', params.library)
  if (typeof params.series === 'string') scope.set('series', params.series)
  return scope.toString()
}

interface TagPage {
  items: string[]
  counts: Record<string,number>
  aliases?: Record<string,string>
  hasMore: boolean
}

export async function loadTagPage(scope: string, term: string, after: string, signal: AbortSignal): Promise<TagPage> {
  await waitForBookEdits()
  signal.throwIfAborted()
  const params = new URLSearchParams(scope)
  params.set('order','popular')
  if (term.trim()) params.set('q',term.trim())
  if (after) params.set('after',after)
  const response = await fetch('/api/shelf/tags?'+params,{signal})
  if (!response.ok) throw Error('无法加载标签')
  return response.json()
}

export function shelfFilters(query: LocationQuery) {
  return Object.fromEntries(filterKeys.map(key => [key, query[key]]))
}

export function appendShelfFilters(params: URLSearchParams, query: LocationQuery) {
  for (const key of singleFilters) {
    const value = query[key]
    if (typeof value === 'string') params.set(key, value)
  }
  for (const key of multipleFilters) {
    for (const value of filterValues(query,key)) params.append(key, value)
  }
}

export function clearShelfFilters(query: LocationQuery) {
  const next = {...query}
  for (const key of [...filterKeys, 'page', 'seriesPage', 'volumePage', 'tagSearch']) delete next[key]
  return next
}
