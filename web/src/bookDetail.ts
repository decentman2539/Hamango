import {computed, ref, watch} from 'vue'
import {useRoute} from 'vue-router'
import {completedScan, type Book} from './library'

import {waitForProgress} from './readStatus'
import {user} from './session'
import {waitForBookEdits} from './bookEdits'
import {markKinds, waitForMarks} from './bookMarks'

interface Detail {
  webtoon?: boolean
  favorite?: boolean
  later?: boolean
  recordedPage?: number
  adPages?: number[]
  download?: boolean
  tagAliases?: Record<string, string>
  readingDirection: '' | 'ltr' | 'rtl' | 'vertical' | 'webtoon'
  format: string
  fileVersion: string
  book: Book
  previous: string
  next: string
  position: number
}

// Keep progress and URLs in archive coordinates. Only the active reader,
// preview grid and spread layout count consecutive visible pages.
export function pageOrder(total:number, hidden:number[] = []) {
  const count = total - hidden.length
  function lowerBound(matches:(page:number, index:number)=>boolean) {
    let lo=0, hi=hidden.length
    while(lo<hi) {
      const mid=(lo+hi) >>> 1
      if(matches(hidden[mid]!,mid)) hi=mid
      else lo=mid+1
    }
    return lo
  }
  return {
    count,
    physical:(n:number) => hidden.length ? n+lowerBound((p,i)=>p-i>n) : n,
    ordinal:(page:number) => Math.min(count, page-lowerBound(p=>p>=page)),
    key:hidden.join(',')
  }
}

function pageURL(id:string, page:number, version:string) {
  return '/api/books/'+encodeURIComponent(id)+'/pages/'+page+'?v='+version
}

export function pagePreviewURL(id:string, page:number, version='', strip=false) {
  return pageURL(id,page,version) + (strip ? '&thumbnail=strip' : '&thumbnail=1')
}

export function crossPageURL(id:string, first:number, second:number, version:string) {
  return '/api/books/'+encodeURIComponent(id)+'/cross-pages/'+first+'/'+second+'?v='+version
}

export function useBookDetail(overview = false) {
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
      await Promise.all([waitForBookEdits(String(id)), overview && waitForProgress(String(id)), overview && waitForMarks(undefined,String(id))])
      if (request.signal.aborted) return
      const prior = overview && detail.value ? {favorite:detail.value.favorite, later:detail.value.later} : undefined
      const response = await fetch('/api/books/' + encodeURIComponent(String(id)) + (overview ? '?overview=1&reader=1' : '?reader=1'), {signal: request.signal})
      if (!response.ok) {
        if (!request.signal.aborted) {
          if (response.status < 500) detail.value = undefined
          error.value = response.status === 404 ? '书籍不存在' : '无法加载卷册'
        }
        return
      }
      const result: Detail = await response.json()
      if (!request.signal.aborted) {
        // A background refresh may have started before the reader saved a mark.
        if (prior && detail.value) {
          for (const kind of markKinds) {
            if (detail.value[kind] !== prior[kind]) result[kind] = detail.value[kind]
          }
        }
        detail.value = result
        if (user.value && typeof result.download === 'boolean') user.value.download = result.download
      }
    } catch {
      if (!request.signal.aborted) {
        error.value = '无法加载卷册'
      }
    }
  }, {immediate:true})
  const book = computed(() => detail.value?.book)
  const isEpub = computed(() => detail.value?.format === 'epub')
  const fileVersion = computed(() => encodeURIComponent(detail.value?.fileVersion ?? ''))
  const imageURL = (page:number) => pageURL(book.value?.id ?? '',page,fileVersion.value)
  const previewURL = (page:number) => pagePreviewURL(book.value?.id ?? '',page,fileVersion.value,detail.value?.webtoon)
  const body = computed(()=>pageOrder(book.value?.pages ?? 0,detail.value?.adPages))
  return {detail, book, body, isEpub, fileVersion, imageURL, previewURL, error, refresh}
}
