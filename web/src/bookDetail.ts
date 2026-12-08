import {computed, ref, watch} from 'vue'
import {useRoute} from 'vue-router'
import {completedScan, type Book, type VolumeMetadata} from './library'

const pendingEdits = new Map<string, Set<Promise<Response>>>()

async function saveEdit(id: string, field: string, method: string, body: unknown) {
  const writes = pendingEdits.get(id) ?? new Set<Promise<Response>>()
  const write = fetch('/api/books/' + encodeURIComponent(id) + '/' + field, {
    method,
    headers: {'Content-Type': 'application/json'},
    body: JSON.stringify(body)
  })
  writes.add(write)
  pendingEdits.set(id, writes)
  try {
    const response = await write
    if (!response.ok) throw Error((await response.text()).trim() || '卷册保存失败')
  } finally {
    writes.delete(write)
    if (!writes.size) pendingEdits.delete(id)
  }
}

export function updateBookTags(id: string, add: string[], remove: string[]) {
  return saveEdit(id, 'tags', 'PATCH', {add, remove})
}

export function updateBookMetadata(id: string, edits: Partial<Record<keyof VolumeMetadata, string | null>>) {
  return saveEdit(id, 'metadata', 'PATCH', edits)
}

export function waitForBookEdits(id?: string) {
  if (id !== undefined) return Promise.allSettled(pendingEdits.get(id) ?? [])
  const writes = Array.from(pendingEdits.values()).flatMap(group => [...group])
  return Promise.allSettled(writes)
}

interface Detail {
  book: Book
  previous: string
  next: string
  position: number
}

export function useBookDetail() {
  const route = useRoute()
  const detail = ref<Detail>()
  const error = ref('')
  const revision = ref(0)
  const refresh = () => { revision.value++ }
  watch([() => route.params.id, revision, completedScan], async ([id], _, cleanup) => {
    const request = new AbortController()
    cleanup(() => request.abort())
    if (detail.value?.book.id !== id) detail.value = undefined
    error.value = ''
    try {
      await waitForBookEdits(String(id))
      if (request.signal.aborted) return
      const response = await fetch('/api/books/' + encodeURIComponent(String(id)), {signal: request.signal})
      if (!response.ok) {
        if (!request.signal.aborted) {
          if (response.status < 500) detail.value = undefined
          error.value = response.status === 404 ? '书籍不存在' : '无法加载卷册'
        }
        return
      }
      const result: Detail = await response.json()
      if (!request.signal.aborted) detail.value = result
    } catch {
      if (!request.signal.aborted) {
        error.value = '无法加载卷册'
      }
    }
  }, {immediate:true})
  return {detail, book: computed(() => detail.value?.book), error, refresh}
}
