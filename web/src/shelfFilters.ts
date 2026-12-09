import type {LocationQuery} from 'vue-router'

const singleFilters = ['format', 'writer', 'publisher', 'language', 'ageRating', 'complete', 'collection', 'readList'] as const
const multipleFilters = ['tag', 'excludeTag', 'state', 'seriesStatus', 'releaseYear', 'genre', 'creator'] as const
const filterKeys = [...singleFilters, ...multipleFilters]

export function shelfFilters(query: LocationQuery) {
  return Object.fromEntries(filterKeys.map(key => [key, query[key]]))
}

export function appendShelfFilters(params: URLSearchParams, query: LocationQuery) {
  for (const key of singleFilters) {
    const value = query[key]
    if (typeof value === 'string') params.set(key, value)
  }
  for (const key of multipleFilters) {
    for (const value of [query[key]].flat()) {
      if (typeof value === 'string') params.append(key, value)
    }
  }
}

export function clearShelfFilters(query: LocationQuery) {
  const next = {...query}
  for (const key of [...filterKeys, 'page', 'seriesPage', 'volumePage', 'tagSearch']) delete next[key]
  return next
}
