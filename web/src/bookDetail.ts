import {computed, ref, watch} from 'vue'
import {useRoute} from 'vue-router'
import type {Book} from './library'

interface Detail {
  book: Book
  previous: string
  next: string
  position: number
}

export function useBookDetail() {
  const route = useRoute()
  const detail = ref<Detail>()
  const status = ref('')
  const revision = ref(0)
  const refresh = () => { revision.value++ }
  watch([() => route.params.id, revision], async ([id], _, cleanup) => {
    const request = new AbortController()
    cleanup(() => request.abort())
    detail.value = undefined
    status.value = '正在加载卷册…'
    try {
      const response = await fetch('/api/books/' + encodeURIComponent(String(id)), {signal: request.signal})
      if (!response.ok) throw Error(response.status === 404 ? '书籍不存在' : '无法加载卷册')
      const result: Detail = await response.json()
      if (!request.signal.aborted) detail.value = result
    } catch (e) {
      if (!request.signal.aborted) status.value = e instanceof Error ? e.message : '无法加载卷册'
    }
  }, {immediate:true})
  return {detail, book: computed(() => detail.value?.book), status, refresh}
}
