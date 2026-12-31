import {ref} from 'vue'

// Shelf ordering belongs to the signed-in account.  Keep one copy in memory so
// switching between the series and volume views does not issue duplicate reads.
// The server stores these values, which also makes the choice follow the user
// to another browser.
export interface ShelfPreferences {
  seriesSort: string
  volumeSort: string
}

const defaults: ShelfPreferences = {seriesSort: '', volumeSort: 'series'}
export const shelfPreferences = ref<ShelfPreferences>({...defaults})
let loadedUser: number | undefined
let loading: Promise<void> | undefined
let mutationVersion = 0
let saveQueue: Promise<void> = Promise.resolve()

export function ensureShelfPreferences(userId?: number): Promise<void> {
  if (!userId) {
    // A logout must discard the previous account's in-memory value. The next
    // login may be the same account, so relying on the numeric id watcher alone
    // would otherwise keep stale preferences without another GET request.
    loadedUser = undefined
    loading = undefined
    mutationVersion++
    shelfPreferences.value = {...defaults}
    return Promise.resolve()
  }
  if (loadedUser === userId) return loading ?? Promise.resolve()
  loadedUser = userId
  const requestVersion = ++mutationVersion
  shelfPreferences.value = {...defaults}
  loading = fetch('/api/me/shelf-preferences').then(async response => {
    if (!response.ok) throw Error('无法读取书架排序')
    const value = await response.json() as Partial<ShelfPreferences>
    if (loadedUser !== userId || mutationVersion !== requestVersion) return
    shelfPreferences.value = {
      seriesSort: typeof value.seriesSort === 'string' ? value.seriesSort : defaults.seriesSort,
      volumeSort: typeof value.volumeSort === 'string' ? value.volumeSort : defaults.volumeSort,
    }
  }).catch(() => {
    // Catalog browsing still works with the built-in ordering when the
    // preference request is unavailable.
  }).finally(() => {
    if (loadedUser === userId) loading = undefined
  })
  return loading
}

export function saveShelfPreference(kind: 'seriesSort' | 'volumeSort', value: string): Promise<void> {
  mutationVersion++
  const version = mutationVersion
  const next = {...shelfPreferences.value, [kind]: value}
  shelfPreferences.value = next
  // Keep writes ordered. Rapid changes coalesce to the newest value before a
  // request starts, and a later request always follows an earlier one that is
  // already in flight.
  saveQueue = saveQueue.catch(() => {}).then(async () => {
    if (version !== mutationVersion) return
    try {
      const response = await fetch('/api/me/shelf-preferences', {
        method: 'PUT',
        headers: {'Content-Type': 'application/json'},
        body: JSON.stringify(shelfPreferences.value),
      })
      if (!response.ok) throw Error('无法保存书架排序')
    } catch {
      // The local value remains useful for this view; it will be reconciled
      // with the account on the next visit.
    }
  })
  return saveQueue
}
