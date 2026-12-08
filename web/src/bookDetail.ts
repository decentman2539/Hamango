import {computed, ref, watch} from 'vue'
import {useRoute} from 'vue-router'
import type {Book} from './library'

const pendingTagWrites = new Map<string, Promise<Response>>()

export async function updateBookTags(id: string, add: string[], remove: string[]) {
  const write = fetch('/api/books/' + encodeURIComponent(id) + '/tags', {
    method: 'PATCH',
    headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({add, remove})
  })
  pendingTagWrites.set(id, write)
  try {
    const response = await write
    if (!response.ok) throw Error('标签保存失败')
  } finally {
    if (pendingTagWrites.get(id) === write) pendingTagWrites.delete(id)
  }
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
  watch([() => route.params.id, revision], async ([id], _, cleanup) => {
    const request = new AbortController()
    cleanup(() => request.abort())
    detail.value = undefined
    error.value = ''
    try {
      const pending = pendingTagWrites.get(String(id))
      if (pending) {
        await pending.catch(() => {})
        if (request.signal.aborted) return
      }
      const response = await fetch('/api/books/' + encodeURIComponent(String(id)), {signal: request.signal})
      if (!response.ok) {
        if (!request.signal.aborted) error.value = response.status === 404 ? '书籍不存在' : '无法加载卷册'
        return
      }
      const result: Detail = await response.json()
      if (!request.signal.aborted) detail.value = result
    } catch {
      if (!request.signal.aborted) error.value = '无法加载卷册'
    }
  }, {immediate:true})
  return {detail, book: computed(() => detail.value?.book), error, refresh}
}
