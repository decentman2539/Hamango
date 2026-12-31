<script setup lang="ts">
import {enterPanel, useDismissOutside} from './dismissOutside'
import LoadingIndicator from './LoadingIndicator.vue'
import PageExplorer from './PageExplorer.vue'
import PageSlider from './PageSlider.vue'
import ComicPage from './ComicPage.vue'
import {X, ChevronLeft, ChevronRight, SkipBack, SkipForward, Images, BookImage, Keyboard, Maximize, Minimize, Settings2, EyeOff} from '@lucide/vue'
import {computed,nextTick,ref,shallowRef,watch,onMounted,onUnmounted} from 'vue'
import {onBeforeRouteLeave,onBeforeRouteUpdate,useRoute,useRouter,type RouteLocationRaw} from 'vue-router'
import {useShelfReturn} from './shelfScroll'
import Webtoon from './Webtoon.vue'
import EpubPage from './EpubPage.vue'
import EpubContents from './EpubContents.vue'
import BookLoadStatus from './BookLoadStatus.vue'
import {crossPageURL,pageOrder,useBookDetail} from './bookDetail'
import {useReadingQuality} from './readingQuality'
import {useReaderZoom} from './readerZoom'
import {enterFullscreen, exitFullscreen, fullscreenMode} from './fullscreen'
import {lastStrip, type PageSize} from './stripWindow'
import {waitForProgress,writeProgress} from './readStatus'
import {completedScan,message,refreshCover} from './library'
import {user} from './session'
import {setBookCover} from './bookEdits'
defineProps<{guiding?:boolean}>()
const route=useRoute(), router=useRouter()
const {book,detail,body,isEpub,fileVersion,imageURL:physicalURL,previewURL,error,refresh}=useBookDetail()
interface CrossPage {fileVersion:string; firstPage:number; secondPage:number; direction:'ltr'|'rtl'; leftCrop:number; rightCrop:number; offsetY:number; gap:number; confidence:number}
const crossPages=ref<CrossPage[]>([])
const crossPageError=ref(false)
const crossPageRevision=ref(0)
watch([() => book.value?.id, fileVersion, crossPageRevision], async ([id, version], _, cleanup) => {
  crossPages.value=[]
  crossPageError.value=false
  if (!id || !version || isEpub.value) return
  const request=new AbortController()
  cleanup(()=>request.abort())
  try {
    const response=await fetch('/api/books/'+encodeURIComponent(id)+'/cross-pages',{signal:request.signal})
    if (!response.ok) throw Error()
    const result=await response.json()
    if (!request.signal.aborted && result.fileVersion===decodeURIComponent(version)) crossPages.value=Array.isArray(result.items)?result.items:[]
  } catch {
    if (!request.signal.aborted) crossPageError.value=true
  }
},{immediate:true})
const showAds=ref(false)
const position=ref(1)
const order=computed(()=>showAds.value ? pageOrder(book.value?.pages ?? 0) : body.value)
const n=computed({
  get:()=>order.value.ordinal(position.value) || 1,
  set:(value:number)=>{position.value=order.value.physical(value)}
})
const crossByOrdinal=computed(() => {
  const result:Array<CrossPage|undefined>=[]
  for (const item of crossPages.value) {
    const first=order.value.ordinal(item.firstPage), second=order.value.ordinal(item.secondPage)
    if (first>0 && second===first+1) { result[first]=item; result[second]=item }
  }
  return result
})
const previewBodyURL=(page:number)=>previewURL(order.value.physical(page))
const imageURL=(page:number)=>physicalURL(order.value.physical(page))
function adsSaved(pages:number[]){
  if(!detail.value)return
  detail.value.adPages=pages
  showAds.value=false
  explorerOpen.value=false
  refreshCover(detail.value.book)
  refresh()
}
const pageURL = computed(() => {
  const cross=activeCross.value
  return cross ? crossPageURL(book.value?.id ?? '',cross.firstPage,cross.secondPage,fileVersion.value) : imageURL(n.value)
})
const privateMode=computed(()=>route.query.incognito==='true')
const returnShelf = useShelfReturn()
const returnShelfLabel = computed(() => returnShelf.value && (router.resolve(returnShelf.value).meta.returnLabel || '返回书架'))
const readingQuery = computed(() => ({...route.query, shelf: returnShelf.value}))
const returnDashboard = computed(() => {
  if (route.query.from === 'home') return {location: {path: '/'}, label: '返回主页'}
  if (route.query.from === 'history') {
    return {location: {path: '/history', query: {page: route.query.historyPage}}, label: '返回历史记录'}
  }
})
interface ListNavigation { id:number; name:string; previous:string; next:string }
const list=ref<ListNavigation>()
const navigationFailed=ref(false)
const navigationMissing=ref(false)
const navigationAttempt=ref(0)
const returnList = computed(() => list.value ? {path: "/readlists/" + list.value.id, query: {page: route.query.listPage}} : undefined)
function returnToOrigin(event: MouseEvent, target: RouteLocationRaw, navigate: (event: MouseEvent) => Promise<unknown>) {
  if (target && !event.defaultPrevented && event.button === 0 &&
      !event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey &&
      router.options.history.state.back === router.resolve(target).fullPath) {
    event.preventDefault()
    router.back()
    return
  }
  void navigate(event)
}
const siblings = computed(() => route.query.list !== undefined && !(navigationMissing.value && returnShelf.value) ? list.value : detail.value)
watch([()=>route.query.list,()=>route.params.id,navigationAttempt,completedScan],async ([listID,bookID],_,cleanup)=>{
 const controller=new AbortController()
 cleanup(()=>controller.abort())
 list.value=undefined
 navigationFailed.value=false
 navigationMissing.value=false
 if(!listID || !bookID)return
 try{
  const response=await fetch('/api/readlists/'+encodeURIComponent(String(listID))+'/navigation/'+encodeURIComponent(String(bookID)),{signal:controller.signal})
  if(response.status===404){
   if(!controller.signal.aborted)navigationMissing.value=true
   return
  }
  if(!response.ok)throw Error()
  const navigation=await response.json()
  if(!controller.signal.aborted)list.value=navigation
 }catch{
  if(!controller.signal.aborted)navigationFailed.value=true
 }
},{immediate:true})
const epubPage=ref<InstanceType<typeof EpubPage>>()
const anchorTarget=ref<{page:number;fragment:string;block?:number}>()
function jumpToEntry(page:number,fragment:string){
  n.value=page
  anchorTarget.value={page,fragment}
}
watch(n,page=>{if(anchorTarget.value?.page!==page)anchorTarget.value=undefined})
const pageFailed = ref(false)
watch([book, n], () => { pageFailed.value = false })
const ready=ref(false)
const resumeFailed = ref(false)
const slowResume = ref(false)
const resumeAttempt = ref(0)
// A preview jump needs the page count. A normal resume only needs the route ID.
watch([() => String(route.params.id),privateMode,resumeAttempt], ([id,incognito],_,cleanup)=>{
 let stopPreview: (()=>void) | undefined
 const request = new AbortController()
 slowResume.value = false
 const timer = window.setTimeout(() => { slowResume.value = true }, 400)
 cleanup(() => { request.abort(); stopPreview?.(); window.clearTimeout(timer) })
 resumeFailed.value=false
 ready.value=false
 anchorTarget.value=undefined
 const history = router.options.history
 const preview = history.state.previewPage
 async function resume() {
  try {
   let page = 1
   if (typeof preview === 'number' && Number.isInteger(preview) && preview >= 1 && book.value && preview <= book.value.pages) {
    history.replace(route.fullPath, {previewPage:null})
    page = preview
   } else if (!incognito) {
    await waitForProgress(id)
    if (request.signal.aborted) return
    const response = await fetch('/api/books/'+encodeURIComponent(id)+'/progress?location=true', {signal:request.signal})
    if (!response.ok) throw Error()
    const loc = await response.json()
    if (request.signal.aborted) return
    page = loc.page
    if (loc.block > 0) anchorTarget.value = {page,fragment:'',block:loc.block}
   }
   position.value = page
   ready.value = true
  } catch {
   if (!request.signal.aborted) resumeFailed.value = true
  } finally {
   window.clearTimeout(timer)
  }
 }
 if (typeof preview === 'number' && book.value?.id !== id) {
  stopPreview = watch(() => book.value?.id, current => {
   if (current !== id) return
   stopPreview?.()
   void resume()
  })
 } else void resume()
},{immediate:true})
function move(delta: number, repeat?: boolean) {
  if (!book.value || !canRender.value || preferencesState.value === 'loading') return
  const group = activeSpread.value
  const target = activeCross.value
    ? (delta < 0 ? order.value.ordinal(activeCross.value.firstPage) - 1 : order.value.ordinal(activeCross.value.secondPage) + 1)
    : group ? (delta < 0 ? group.first - 1 : group.last + 1) : n.value + delta
  if (target >= 1 && target <= order.value.count) {
    boundaryBook.value = undefined
    goToPage(target)
  } else if (repeat !== undefined && !continuous.value && !isEpub.value) {
    confirmAdjacentBook(delta < 0, repeat)
  }
}
let recordedScrollTop: number | undefined
function flushScroll() {
  if (stage.value && recordedScrollTop !== stage.value.scrollTop) recordScroll()
}
onBeforeRouteLeave(flushScroll)
onBeforeRouteUpdate(flushScroll)
function recordScroll(){
 if (continuous.value) { webtoon.value?.sample(); return }
 const block=epubPage.value?.visibleBlock()
 if(block!==undefined)record(block)
}
const failedSave = ref<{id:string; page:number; block:number}>()
let latestRecord = 0
const displayedPage = ref('')
function record(block=0, page=activeCross.value?.secondPage ? order.value.ordinal(activeCross.value.secondPage) : activeSpread.value?.last ?? n.value){
 if (!isEpub.value && ready.value) displayedPage.value = pageURL.value
 const b=book.value
 if(!b||privateMode.value||!ready.value||(!isEpub.value && preferencesState.value === 'loading'))return
 const attempt = ++latestRecord
 failedSave.value = undefined
 recordedScrollTop = stage.value?.scrollTop
 void writeProgress(b.id, {
   method:'PUT', headers:{'Content-Type':'application/json'}, keepalive:true, body:JSON.stringify({page:order.value.physical(page),block})
 }, '?location=true').catch(() => {
   if (book.value?.id === b.id && attempt !== latestRecord) return
   if (viewport.value && book.value?.id === b.id && (activeCross.value?.secondPage ? order.value.ordinal(activeCross.value.secondPage) : activeSpread.value?.last ?? n.value) === page && !privateMode.value) {
     failedSave.value = {id:b.id, page, block}
     return
   }
   message.value = `《${b.title}》第 ${page} 页的阅读进度保存失败`
 })
}
type Direction = 'ltr' | 'rtl' | 'vertical'
type Scale = 'screen' | 'width' | 'height' | 'original'
const pagedLayouts = ['single', 'cover', 'paired'] as const
type Layout = typeof pagedLayouts[number] | 'webtoon'
const sidePaddings = [0, 5, 10, 15, 20, 25, 30, 35, 40]
const pageGaps = [0, 5, 10, 15]
interface Preferences { animate:boolean; pageGap: number; sidePadding: number; layout: Layout; pagedLayout: typeof pagedLayouts[number]; background:'auto'|'black'|'gray'|'white'; direction: Direction; scale: Scale; continuousScale: 'width' | 'original'; swipe: boolean }
const preferences = ref<Preferences>({ animate:false, layout: 'single', pagedLayout: 'single', direction: 'ltr', scale: 'screen', continuousScale: 'width', pageGap: 0, sidePadding: 0, swipe: false, background:'auto' })
const settings = ref(false)
const settingsButton = ref<HTMLButtonElement>()
const settingsPanel = ref<HTMLElement>()
useDismissOutside(() => settings.value, () => [settingsButton.value, settingsPanel.value], () => settings.value = false)

function dismissSettings() {
  settings.value = false
  settingsButton.value?.focus()
}
const controls = ref(false)
const saving = ref(false)
const preferenceSaveFailed = ref(false)
const volumeDirection = ref<Direction>()
const volumeLayout = ref<Layout>()
const stripBook = computed(() => detail.value?.webtoon === true)
const overrideKey = computed(() => stripBook.value && user.value
  ? `reader.direction.${user.value.id}.${book.value?.id}.${fileVersion.value}` : '')
watch([() => route.params.id, overrideKey], ([,key]) => {
  volumeDirection.value = undefined
  volumeLayout.value = undefined
  if (!key) return
  try {
    const direction = sessionStorage.getItem(key)
    if (direction === 'webtoon') volumeLayout.value = direction
    else if (direction === 'ltr' || direction === 'rtl' || direction === 'vertical') volumeDirection.value = direction
  } catch { /* This visit still supports manual switching. */ }
}, {immediate:true})
const seriesDirection = computed(() => detail.value?.readingDirection)
const readingDirection = computed(() => {
  const series = seriesDirection.value
  const direction = volumeDirection.value ?? (series && series !== 'webtoon' ? series : preferences.value.direction)
  return isEpub.value && direction === 'vertical' ? 'ltr' : direction
})
const autoStrip = computed(() => stripBook.value && !volumeDirection.value && !volumeLayout.value &&
  !seriesDirection.value && preferences.value.layout !== 'webtoon')
const readingLayout = computed(() => {
  if (volumeLayout.value) return volumeLayout.value
  if (volumeDirection.value) return preferences.value.pagedLayout
  if (autoStrip.value || seriesDirection.value === 'webtoon') return 'webtoon'
  return seriesDirection.value ? preferences.value.pagedLayout : preferences.value.layout
})
function changeDirection(direction: Direction | 'webtoon') {
  if (saving.value || preferencesState.value !== 'ready') return
  if (stripBook.value || seriesDirection.value) {
    if (direction === 'webtoon') volumeLayout.value = 'webtoon'
    else {
      volumeDirection.value = direction
      if (continuous.value) volumeLayout.value = preferences.value.pagedLayout
    }
    if (overrideKey.value) {
      try { sessionStorage.setItem(overrideKey.value, direction) } catch { /* In-memory only. */ }
    }
    return
  }
  if (direction === 'webtoon') return savePreferences({layout:'webtoon'})
  return savePreferences(continuous.value ? {direction, layout: preferences.value.pagedLayout} : {direction})
}
const preferencesState = ref<'loading' | 'ready' | 'failed'>('loading')
const stage = ref<HTMLElement>()
const viewport = ref<HTMLElement>()
const toolbar = ref<HTMLElement>()
const footer = ref<HTMLElement>()
function measuredInset(elementRef: typeof toolbar, initial = 0) {
  const inset = ref(initial)
  watch(elementRef, (element, _, cleanup) => {
    if (!element) {
      inset.value = initial
      return
    }
    const measure = () => {
      inset.value = Math.ceil(element.getBoundingClientRect().height) + 8
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(element)
    cleanup(() => observer.disconnect())
  }, {flush:'post'})
  return inset
}
const chapterInset = measuredInset(toolbar, 72)
const bottomInset = measuredInset(footer)

async function readPreferences() {
  preferencesState.value = 'loading'
  try {
    const response = await fetch('/api/me/reader-preferences')
    if (!response.ok) throw Error()
    preferences.value = await response.json()
    preferencesState.value = 'ready'
  } catch {
    preferencesState.value = 'failed'
  }
}

const isPDF = computed(() => detail.value?.format === 'pdf')
const continuous = computed(() => !isEpub.value && readingLayout.value === 'webtoon')
const activeCross=computed(() => !continuous.value ? crossByOrdinal.value[n.value] : undefined)
const {quality, current, next, limited, prefetch} = useReadingQuality(pageURL)
const isZip = computed(() => detail.value?.format === 'zip')
const originalScale = computed(() => (continuous.value ? preferences.value.continuousScale : preferences.value.scale) === 'original')
function qualityQuery(mode:typeof current.value) {
  if (!isZip.value || originalScale.value || mode === 'original') return ''
  return '&quality=' + mode
}
const variant = computed(() => qualityQuery(current.value))
const readingURL = (page:number, preload = false) => {
  if (page < 0) {
    const cross=crossPages.value.find(item=>item.firstPage===-page)
    return cross ? crossPageURL(book.value?.id ?? '',cross.firstPage,cross.secondPage,fileVersion.value) : ''
  }
  return imageURL(page) + (preload ? qualityQuery(next.value) : variant.value)
}
watch(variant, () => { pageFailed.value = false })
const vertical = computed(() => !isEpub.value && !continuous.value && readingDirection.value === 'vertical')
const horizontalDirection = computed(() => readingDirection.value === 'rtl' ? 'rtl' : 'ltr')
const doublePage = computed(() => !isEpub.value && ['cover', 'paired'].includes(readingLayout.value))
const needsSizes = computed(() => doublePage.value || continuous.value)
const pageSizes = shallowRef<(PageSize | undefined)[]>()
const webtoon = ref<InstanceType<typeof Webtoon>>()
const zoom = useReaderZoom(stage,computed(()=>book.value?.id),stripBook,()=>webtoon.value?.zoomed())
const zoomable = computed(()=>canRender.value && !isEpub.value && !pageFailed.value)
function goToPage(page:number) {
  if (continuous.value) webtoon.value?.jump(page)
  else n.value = page
}
const sizeError = ref(false)
// A failed look-ahead must not take away a page already on screen.
const orientationFailed = computed(() => sizeError.value && !pageSizes.value?.[n.value-1])
const orientationAttempt = ref(0)
// ZIP entries support random access. Spreads need all preceding orientations;
// a solid archive or PDF is better read in one pass.
const explorerOpen = ref(false)
const visible = ref(!document.hidden)
const pageSlider = ref<InstanceType<typeof PageSlider>>()
const idleStrip = computed(() => pageSlider.value && !pageSlider.value.scrubbing && stripBook.value &&
  !explorerOpen.value && !settings.value && visible.value && !limited.value && displayedPage.value===pageURL.value)
const sizeBlock = 8
async function fetchSizes(url:string, selection:number[], signal:AbortSignal, low=false):Promise<PageSize[]> {
  const response = await fetch(url + (selection.length ? '&pages='+selection.join(',') : ''), {signal, priority:low?'low':'auto'})
  if (!response.ok) throw Error()
  const pages:PageSize[] = await response.json()
  if (pages.length !== (selection.length || book.value?.pages)) throw Error()
  return pages
}
const sizeMode = computed(() => {
  if (!needsSizes.value || !ready.value || preferencesState.value === 'loading') return
  return continuous.value && isZip.value && (book.value?.pages ?? 0) > 2*sizeBlock ? 'window' : 'full'
})
watch([() => book.value?.id, () => book.value?.pages, fileVersion, sizeMode, () => order.value.key, orientationAttempt],
  ([id, count, version, mode], _, cleanup) => {
    pageSizes.value = undefined
    sizeError.value = false
    if (!id || !count || !mode) return
    const visible = order.value
    const url = `/api/books/${id}/page-sizes?v=${version}`
    const owner = mode==='window' && stripBook.value && version && count<=8192 ? user.value : undefined
    const key = url+':'+count+':'+visible.key
    const previous = owner && lastStrip.get(owner)
    if (previous?.key===key) {
      pageSizes.value = previous.sizes
      return
    }
    // Keep measured headers across canceled refinements. Publish a snapshot
    // only for a foreground window or once the whole timeline is ready.
    const sizes = Array<PageSize | undefined>(mode==='window' ? visible.count : 0)
    async function fill(indices:number[], signal:AbortSignal, low=false) {
      const pages = await fetchSizes(url,indices.map(i=>visible.physical(i+1)),signal,low)
      if (signal.aborted) return
      indices.forEach((index,j)=>{sizes[index]=pages[j]})
    }
    // Overlap each block on both sides so normal scrolling can
    // continue during a fetch. A distant jump only needs its own block.
    const blockStart = () => mode === 'full' ? 0 : Math.floor((n.value-1)/sizeBlock)*sizeBlock
    const stop = watch(blockStart, async (start, _, cancel) => {
      sizeError.value = false
      const missing:number[] = []
      if (mode === 'window') {
        const margin = sizeBlock / 2
        const end = Math.min(visible.count, start + sizeBlock + margin)
        let publish = false
        for (let i=Math.max(0, start-margin); i<end; i++) {
          if (!sizes[i]) missing.push(i)
          else if (!pageSizes.value?.[i]) publish = true
        }
        if (!missing.length) {
          if (publish) pageSizes.value = sizes.slice()
          return
        }
      }
      const request = new AbortController()
      cancel(() => request.abort())
      try {
        if (mode === 'full') {
          const pages = await fetchSizes(url,[],request.signal)
          if (request.signal.aborted) return
          pageSizes.value = visible.key ? Array.from({length:visible.count}, (_,i)=>pages[visible.physical(i+1)-1]) : pages
        } else {
          await fill(missing,request.signal)
          if (!request.signal.aborted) pageSizes.value = sizes.slice()
        }
      } catch {
        if (!request.signal.aborted) sizeError.value = true
      }
    }, {immediate:true})
    cleanup(stop)
    if (mode!=='window') return
    // A jump or scrub must not queue behind a full archive scan.
    const refine = watch([idleStrip,n], ([idle],_,cancel) => {
      if (!idle || !sizes.includes(undefined)) return
      const request = new AbortController()
      const timer = window.setTimeout(async () => {
        let block:number[] = []
        try {
          for (let i=0;i<sizes.length;i++) {
            if (!sizes[i]) block.push(i)
            if (block.length===32 || (block.length && i===sizes.length-1)) {
              await fill(block,request.signal,true)
              if (request.signal.aborted) return
              block = []
            }
          }
          const complete = sizes.slice()
          pageSizes.value = complete
          if (owner && complete.every((s):s is PageSize=>!!s && s.width>0 && s.height>0)) {
            lastStrip.set(owner,{key,sizes:complete})
          }
        } catch { /* Foreground windows retry missing dimensions on demand. */ }
      },1500)
      cancel(()=>{window.clearTimeout(timer);request.abort()})
    }, {immediate:true})
    cleanup(refine)
  }, {immediate:true})

const canRender = computed(() => ready.value && preferencesState.value !== 'loading' && (!needsSizes.value || pageSizes.value !== undefined))
const stripNotice = ref(false)
watch(() => canRender.value && autoStrip.value && preferencesState.value === 'ready' && book.value?.id, (id, _, cleanup) => {
  stripNotice.value = !!id
  if (!id) return
  const timer = window.setTimeout(() => { stripNotice.value = false }, 2200)
  cleanup(() => window.clearTimeout(timer))
})
interface Spread {first: number; last: number; blank?: 'before' | 'after'}
const spreadByPage = computed(() => {
  if (!doublePage.value || !pageSizes.value) return []
  const pages = pageSizes.value.map(size => !size || size.width <= 0 || size.height <= 0 || size.width > size.height)
  const groups: Spread[] = []
  const cover = readingLayout.value === 'cover'
  for (let first = 1; first <= pages.length;) {
    const solo = cover && (first === 1 || first === pages.length)
    const next = first + 1
    const pair = !solo && !pages[first - 1] && next <= pages.length && !pages[next - 1] && (!cover || next < pages.length)
    const last = pair ? next : first
    const blank = solo && !pages[first - 1] ? (first === 1 ? 'before' : 'after') : undefined
    const group: Spread = {first, last, blank}
    for (let page = first; page <= last; page++) groups[page] = group
    first = last + 1
  }
  return groups
})
const activeSpread = computed(() => spreadByPage.value[n.value])
const displayedPages = computed(() => {
  const cross=activeCross.value
  if (cross) return [-cross.firstPage]
  const group = activeSpread.value
  if (!group) return [n.value]
  if (group.first !== group.last) return [group.first, group.last]
  if (group.blank === 'before') return [0, group.first]
  if (group.blank === 'after') return [group.first, 0]
  return [group.first]
})
const coverMenu = ref<HTMLElement>()
const coverSaving = ref(false)
const coverNotice = ref('')
let coverTimer: number | undefined
const crossPanel = ref(false)
const crossDetecting = ref(false)
const crossCandidates = ref<(CrossPage & {needsReview?:boolean})[]>([])
const crossNotice = ref('')
async function detectCrossPages() {
  if (!book.value || crossDetecting.value) return
  crossDetecting.value=true
  crossNotice.value=''
  try {
    const response=await fetch('/api/books/'+encodeURIComponent(book.value.id)+'/cross-pages/detect',{method:'POST'})
    if (!response.ok) throw Error()
    const result=await response.json()
    crossCandidates.value=Array.isArray(result.items)?result.items:[]
    crossPanel.value=true
    crossNotice.value=crossCandidates.value.length ? `找到 ${crossCandidates.value.length} 个候选，请逐项确认` : '没有找到可靠候选'
  } catch { crossNotice.value='跨页识别失败，请重试' }
  finally { crossDetecting.value=false }
}
async function confirmCrossPage(candidate:CrossPage & {needsReview?:boolean}) {
  if (!book.value || !detail.value) return
  const response=await fetch('/api/books/'+encodeURIComponent(book.value.id)+'/cross-pages',{method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify({...candidate,fileVersion:detail.value.fileVersion})})
  if (!response.ok) { crossNotice.value=response.status===409?'文件已变化，请重新识别':'跨页保存失败'; return }
  crossCandidates.value=crossCandidates.value.filter(item=>item.firstPage!==candidate.firstPage || item.secondPage!==candidate.secondPage)
  crossPageRevision.value++
  crossNotice.value=`已确认第 ${candidate.firstPage}–${candidate.secondPage} 页`
}
async function deleteCrossPage(item:CrossPage) {
  if (!book.value) return
  const response=await fetch('/api/books/'+encodeURIComponent(book.value.id)+'/cross-pages/'+item.firstPage+'/'+item.secondPage+'?v='+fileVersion.value,{method:'DELETE'})
  if (!response.ok) { crossNotice.value=response.status===409?'文件已变化，请重新读取':'取消拼接失败'; return }
  crossPageRevision.value++
  crossNotice.value=`已取消第 ${item.firstPage}–${item.secondPage} 页的拼接`
}
const coverPages = computed(() => {
  const pages = displayedPages.value.filter(page => page > 0 && !detail.value?.adPages?.includes(order.value.physical(page)))
  return horizontalDirection.value === 'rtl' ? pages.reverse() : pages
})
const canSetCover = computed(() => !coverSaving.value && !pageFailed.value && !orientationFailed.value &&
  coverPages.value.length > 0 && displayedPage.value === imageURL(activeSpread.value?.last ?? n.value))
function clearCoverNotice() {
  window.clearTimeout(coverTimer)
  coverNotice.value = ''
}
watch(() => book.value?.id, clearCoverNotice)
onUnmounted(clearCoverNotice)
async function useCover(page: number) {
  const current = book.value
  if (!current || !canSetCover.value || !coverPages.value.includes(page)) return
  coverMenu.value?.hidePopover()
  clearCoverNotice()
  coverSaving.value = true
  try {
    await setBookCover(current, order.value.physical(page), detail.value?.fileVersion)
    if (!viewport.value || current.id !== book.value?.id) return
    coverNotice.value = '已将第 ' + page + ' 页设为封面'
    coverTimer = window.setTimeout(clearCoverNotice, 2200)
  } catch (e) {
    if (viewport.value && current.id === book.value?.id)
      message.value = e instanceof Error && !(e instanceof TypeError) ? e.message : '封面保存失败，请重试'
  } finally {
    coverSaving.value = false
  }
}
const scaleOptions = [
  {value:'screen', label:'适应屏幕'}, {value:'width', label:'适应宽度'}, {value:'height', label:'适应高度'}, {value:'original', label:'原始尺寸'}
] as const

async function changeLayout(layout: Layout) {
  if (saving.value || preferencesState.value !== 'ready' || layout === readingLayout.value) return
  if (stripBook.value || seriesDirection.value === 'webtoon' || volumeLayout.value) volumeLayout.value = layout
  else await savePreferences({layout})
}

async function changePreference(key: keyof Preferences, event: Event) {
  const input = event.target as HTMLInputElement | HTMLSelectElement
  const value = input instanceof HTMLInputElement ? input.checked : input.value
  const hadFocus = document.activeElement === input
  if (key === 'direction') await changeDirection(value as Direction | 'webtoon')
  else if (key === 'layout') await changeLayout(value as Layout)
  else if (key === 'pageGap' || key === 'sidePadding') await savePreferences({[key]: Number(value)})
  else await savePreferences({[key]: value})
  if (input instanceof HTMLInputElement) input.checked = Boolean(preferences.value[key])
  else input.value = String(key === 'direction' ? (continuous.value ? 'webtoon' : readingDirection.value) : key === 'layout' ? readingLayout.value : preferences.value[key])
  await nextTick()
  if (hadFocus && input.isConnected && document.activeElement === document.body) {
    input.focus({preventScroll:true})
  }
}

async function savePreferences(change: Partial<Preferences>) {
  if (saving.value || preferencesState.value !== 'ready') return
  const updated = {...preferences.value, ...change}
  if (updated.layout !== 'webtoon') updated.pagedLayout = updated.layout
  saving.value = true
  try {
    const response = await fetch('/api/me/reader-preferences', {
      method: 'PUT',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify(updated)
    })
    if (!response.ok) throw Error()
    preferences.value = updated
    preferenceSaveFailed.value = false
  } catch {
    preferenceSaveFailed.value = true
  } finally {
    saving.value = false
  }
}

function toggleSettings() {
  if (settings.value) dismissSettings()
  else {
    controls.value = true
    settings.value = true
  }
}

const controlsButton = ref<HTMLButtonElement>()
async function toggleControls() {
  const restoreFocus = controlsButton.value === document.activeElement ||
    toolbar.value?.contains(document.activeElement) || footer.value?.contains(document.activeElement)
  controls.value = !controls.value
  if (!controls.value) {
    editingPage.value = false
    settings.value = false
  }
  if (restoreFocus) {
    await nextTick()
    controlsButton.value?.focus({preventScroll:true})
  }
}
function turnSide(side: number, repeat?: boolean) {
  if (preferencesState.value === 'failed') {
    controls.value = true
    settings.value = true
    return
  }
  if (!ready.value || preferencesState.value !== 'ready') return
  move(!continuous.value && readingDirection.value === 'rtl' ? -side : side, repeat)
}
type SwipePoint = Pick<PointerEvent, 'clientX' | 'clientY'>
type TouchOrigin = SwipePoint & {atStart:boolean; atEnd:boolean}
let touchStart: TouchOrigin | undefined
let dragStart: PointerEvent | undefined
let pan: {x:number;y:number} | undefined
let suppressClick = false
function canSwipe() {
  return preferences.value.swipe && !continuous.value && !isEpub.value && canRender.value &&
    !pageFailed.value && (window.visualViewport?.scale ?? 1) <= 1.01
}
function swipeDistance(start: SwipePoint | TouchOrigin, end: SwipePoint) {
  const dx = end.clientX - start.clientX
  const dy = end.clientY - start.clientY
  const distance = vertical.value ? dy : dx
  const cross = vertical.value ? dx : dy
  if (Math.abs(distance) < 2*Math.abs(cross)) return 0
  if ('atStart' in start && !(distance>0 ? start.atStart : start.atEnd)) return 0
  return distance
}
function turnBySwipe(start: SwipePoint, end: SwipePoint) {
  const distance = swipeDistance(start,end)
  if (!canSwipe() || Math.abs(distance)<48) return false
  turnSide(distance < 0 ? 1 : -1, false)
  return true
}
function startDrag(event: PointerEvent) {
  // Pointer capture prevents the native blur on mouse and pen swipes.
  editingPage.value = false
  suppressClick = false
  if (event.pointerType === 'touch' || !event.isPrimary || event.button !== 0) return
  const surface = event.currentTarget as HTMLElement
  if ((event.target as Element).closest('button')) return
  const scrollable = surface.scrollWidth > surface.clientWidth || surface.scrollHeight > surface.clientHeight
  pan = zoomable.value && scrollable && (continuous.value || zoom.scale.value > 1 || !canSwipe())
    ? {x:surface.scrollLeft,y:surface.scrollTop} : undefined
  if (!pan && !canSwipe()) return
  // Keep the gesture on the reader instead of starting a native image drag.
  event.preventDefault()
  surface.setPointerCapture(event.pointerId)
  dragStart = event
}
function drag(event:PointerEvent) {
  if (!pan || !dragStart || dragStart.pointerId !== event.pointerId) return
  const dx = event.clientX-dragStart.clientX, dy = event.clientY-dragStart.clientY
  if (!suppressClick && Math.hypot(dx,dy)<=6) return
  suppressClick = true
  stage.value?.scrollTo(pan.x-dx,pan.y-dy)
}
function finishDrag(event: PointerEvent) {
  const start = dragStart
  if (!start || start.pointerId !== event.pointerId) return
  dragStart = undefined
  // A pointerup can also synthesize a click in the opposite page-turn zone.
  suppressClick ||= Math.hypot(event.clientX - start.clientX, event.clientY - start.clientY) > 6
  if (suppressClick && !pan) turnBySwipe(start, event)
  pan = undefined
}
function startSwipe(event: TouchEvent) {
  touchStart = undefined
  if (zoomable.value && event.touches.length > 1) {
    suppressClick = true
    zoom.startPinch(event)
    return
  }
  if (event.touches.length !== 1 || !canSwipe()) return
  // A pan that reaches the edge must not also turn the page on release.
  const el = event.currentTarget as HTMLElement
  const pos = vertical.value ? el.scrollTop : el.scrollLeft
  const max = vertical.value ? el.scrollHeight-el.clientHeight : el.scrollWidth-el.clientWidth
  const {clientX,clientY} = event.touches[0]
  touchStart = {clientX,clientY,atStart:pos<=2,atEnd:pos>=max-2}
}
function trackSwipe(event: TouchEvent) {
  if (event.touches.length !== 1) {
    touchStart = undefined
    zoom.movePinch(event)
    return
  }
  if (!touchStart) return
  const point=event.touches[0]
  if (swipeDistance(touchStart,point)) {
    if (event.cancelable) event.preventDefault()
  } else if (Math.hypot(point.clientX-touchStart.clientX,point.clientY-touchStart.clientY)>10) {
    touchStart=undefined
  }
}
function finishSwipe(event: TouchEvent) {
  zoom.endPinch()
  const start = touchStart
  touchStart = undefined
  if (!start || event.touches.length) return
  if (turnBySwipe(start, event.changedTouches[0]) && event.cancelable) event.preventDefault()
}
function tap(event: MouseEvent) {
  if (suppressClick) {
    suppressClick = false
    return
  }
  const surface = event.currentTarget as HTMLElement
  const selection = window.getSelection()
  if (selection && !selection.isCollapsed && surface.contains(selection.anchorNode)) return
  if (continuous.value) {
    void toggleControls()
    return
  }
  const bounds = surface.getBoundingClientRect()
  const position = vertical.value ? (event.clientY - bounds.top) / bounds.height : (event.clientX - bounds.left) / bounds.width
  if (position < 0.3) turnSide(-1, false)
  else if (position > 0.7) turnSide(1, false)
  else toggleControls()
}

const explorer=ref<InstanceType<typeof PageExplorer>>()
watch([displayedPage, pageURL, explorerOpen, visible, pageFailed, limited], ([displayed], _, cleanup) => {
  const page = activeCross.value?.secondPage ? order.value.ordinal(activeCross.value.secondPage) : activeSpread.value?.last ?? n.value
  if (displayed !== pageURL.value || activeCross.value || explorerOpen.value || !visible.value || pageFailed.value || limited.value) return
  const request = new AbortController()
  const url = previewBodyURL(page)+'&warm=1'
  const timer = window.setTimeout(() => {
    void fetch(url, {signal:request.signal, priority:'low'}).catch(() => {})
  }, 700)
  cleanup(() => { window.clearTimeout(timer); request.abort() })
})
function toggleExplorer() {
  if (canRender.value && !isEpub.value) explorerOpen.value = !explorerOpen.value
}
function selectPreview(page:number, reveal:boolean) {
  explorerOpen.value = false
  if (showAds.value !== reveal) {
    position.value = page
    showAds.value = reveal
  } else goToPage(order.value.ordinal(page))
}
watch(() => route.params.id, () => { explorerOpen.value = false; showAds.value=false })

const shortcutHelp = ref<HTMLDialogElement>()
const shortcuts = computed(() => [
  ...(continuous.value ? [['↑ / ←', '向上滚动'], ['↓ / →', '向下滚动']]
    : isEpub.value ? [['← / →', '翻页']]
    : [[readingDirection.value === 'rtl' ? '↑ / →' : '↑ / ←', '上一页'],
       [readingDirection.value === 'rtl' ? '↓ / ←' : '↓ / →', '下一页']]),
  ...(!isEpub.value ? [['Ctrl + 滚轮 / 双指', '缩放画面'], ['拖动', '平移放大的画面']] : []),
  ...(continuous.value ? [['拖动 / 滚轮', '滚动卷轴']] : []),
  ...(continuous.value && stripBook.value ? [['按住进度条上移', '左右拖动细调']] : []),
  ...(continuous.value ? [['Space / PageUp / PageDown', '按屏滚动'], ['N', '切换页间距'], ['P', '切换两侧留白']] : []),
  ...(!continuous.value && !isEpub.value ? [['Space / PageDown / PageUp', '整页翻阅']] : []),
  ['Home / End', '首页 / 末页'],
  [isEpub.value ? 'L / R' : 'L / R / V', '切换阅读方向'],
  ...(!isEpub.value && !continuous.value ? [['W', '进入竖向滚动'], ['D', '切换翻页布局']] : []),
  ...(!isEpub.value ? [['T', '页面缩略图']] : []),
  ['C', '切换缩放'], ['F', '切换全屏'], ['M', '显示或隐藏工具栏'], ['S', '阅读设置']
])

watch(() => route.params.id, () => shortcutHelp.value?.close())

const boundaryBook = ref<'previous' | 'next'>()
watch([() => route.params.id, continuous, n], () => { boundaryBook.value = undefined })

function confirmAdjacentBook(backward: boolean, repeat: boolean) {
  const direction = backward ? 'previous' : 'next'
  const target = siblings.value?.[direction]
  if (!target) {
    boundaryBook.value = undefined
    return
  }
  if (repeat) return
  if (boundaryBook.value === direction) {
    boundaryBook.value = undefined
    void router.push({path: '/book/' + target + '/read', query: readingQuery.value})
  } else boundaryBook.value = direction
}

function scrollContinuous(backward: boolean, repeat: boolean, pixels?: number) {
  const element = stage.value
  if (!element) return
  const atEdge = backward ? element.scrollTop <= 1 :
    element.scrollHeight - element.clientHeight - element.scrollTop <= 1
  if (atEdge) {
    confirmAdjacentBook(backward, repeat)
    return
  }
  boundaryBook.value = undefined
  element.scrollBy(0, (backward ? -1 : 1) * (pixels ?? Math.round(element.clientHeight * 0.9)))
}

function retryPage(event: MouseEvent) {
  pageFailed.value = false
  if (event.detail === 0) viewport.value?.focus({preventScroll: true})
}

function key(event: KeyboardEvent) {
  if (viewport.value?.querySelector(":popover-open")) return
  if (event.altKey || event.ctrlKey || event.metaKey || event.isComposing) return
  const pressed = /^[A-Z]$/.test(event.key) ? event.key.toLowerCase() : event.key
  if (shortcutHelp.value?.open) {
    if (pressed === 'h' && !event.repeat) shortcutHelp.value.close()
    return
  }
  if (explorerOpen.value) {
    if (pressed === 't' && !event.repeat && !explorer.value?.saving) toggleExplorer()
    return
  }
  if (settings.value && pressed !== 'Escape' && pressed !== 's') return
  if (event.target === pageSlider.value?.input) {
    // The slider handles navigation keys natively, including RTL movement.
    if (!['r', 'l', 'v', 'w', 'd', 'c', 's', 'm', 'f', 't', 'h', 'n', 'p', 'Escape'].includes(pressed)) return
  } else if ((event.target as HTMLElement)?.matches('input, select, textarea')) {
    return
  }
  switch (pressed) {
    case 'r':
    case 'l':
    case 'v': {
      if (isEpub.value && pressed === 'v') return
      const direction = pressed === 'v' ? 'vertical' : pressed === 'r' ? 'rtl' : 'ltr'
      if (!event.repeat && (continuous.value || direction !== readingDirection.value)) {
        void changeDirection(direction)
      }
      break
    }
    case 'w':
      if (isEpub.value || continuous.value) return
      if (!event.repeat) void changeDirection('webtoon')
      break
    case 'd': {
      const layout = readingLayout.value
      if (isEpub.value || layout === 'webtoon') return
      const next = (pagedLayouts.indexOf(layout) + 1) % pagedLayouts.length
      if (!event.repeat) void changeLayout(pagedLayouts[next])
      break
    }
    case 'p': {
      if (!continuous.value) return
      const index = sidePaddings.indexOf(preferences.value.sidePadding)
      if (!event.repeat) void savePreferences({sidePadding: sidePaddings[(index + 1) % sidePaddings.length]})
      break
    }
    case 'n': {
      if (!continuous.value) return
      const index = pageGaps.indexOf(preferences.value.pageGap)
      if (!event.repeat) void savePreferences({pageGap: pageGaps[(index + 1) % pageGaps.length]})
      break
    }
    case 'c': {
      if (continuous.value) {
        if (!event.repeat) void savePreferences({continuousScale: preferences.value.continuousScale === 'width' ? 'original' : 'width'})
        break
      }
      const index = scaleOptions.findIndex(option => option.value === preferences.value.scale)
      if (!event.repeat) void savePreferences({scale: scaleOptions[(index + 1) % scaleOptions.length].value})
      break
    }
    case 'h': if (!event.repeat) shortcutHelp.value?.showModal(); break
    case 't': if (!event.repeat) toggleExplorer(); break
    case 's': if (!event.repeat) toggleSettings(); break
    case 'm': if (!event.repeat) toggleControls(); break
    case 'f': if (!event.repeat) void fullscreen(); break
    case ' ':
    case 'PageDown':
    case 'PageUp': {
      if (!stage.value) return
      if (pressed === ' ' && (event.target as HTMLElement)?.closest('button, a, summary')) return
      const backward = pressed === 'PageUp' || (pressed === ' ' && event.shiftKey)
      if (continuous.value) scrollContinuous(backward, event.repeat)
      else if (!isEpub.value && stage.value.scrollHeight <= stage.value.clientHeight + 1) move(backward ? -1 : 1, event.repeat)
      else return
      break
    }
    case 'ArrowLeft':
    case 'ArrowRight':
    case 'ArrowDown':
    case 'ArrowUp': {
      const horizontal = pressed === 'ArrowLeft' || pressed === 'ArrowRight'
      const backward = pressed === 'ArrowUp' || pressed === 'ArrowLeft'
      if (continuous.value) scrollContinuous(backward, event.repeat, 80)
      else if (horizontal) turnSide(backward ? -1 : 1, event.repeat)
      else if (!isEpub.value) move(backward ? -1 : 1, event.repeat)
      else return
      break
    }
    case 'Home': goToPage(1); break
    case 'End': if (book.value) goToPage(order.value.count); break
    case 'Escape':
      boundaryBook.value = undefined
      if (settings.value) dismissSettings()
      if (!controls.value) void toggleControls()
      break
    default: return
  }
  event.preventDefault()
}
function fullscreen() {
  if (fullscreenMode.value) exitFullscreen()
  else void enterFullscreen('reader')
}
async function changeSessionFullscreen(event: Event) {
  const input = event.target as HTMLInputElement
  if (input.checked) await enterFullscreen('session')
  else exitFullscreen()
  input.checked = fullscreenMode.value === 'session'
}

const previousPageButton = ref<HTMLButtonElement>()
const nextPageButton = ref<HTMLButtonElement>()
const editingPage = ref(false)
const jumpInput = ref<HTMLInputElement>()
watch(jumpInput, input => {
  input?.focus({preventScroll:true})
  input?.select()
}, {flush:'post'})
function submitPage(input:HTMLInputElement) {
  editingPage.value = false
  if (input.value && input.validity.valid) goToPage(input.valueAsNumber)
  pageSlider.value?.focus()
}
watch(n, page => {
  if (isEpub.value) stage.value?.scrollTo(0, 0)
  const focused = document.activeElement
  if ((page === 1 && focused === previousPageButton.value) ||
      (page === order.value.count && focused === nextPageButton.value)) {
    pageSlider.value?.focus()
  }
})
function saveWhenHidden() {
  visible.value = !document.hidden
  if (document.visibilityState === 'hidden') flushScroll()
}
onMounted(() => {
  readPreferences()
  window.addEventListener('keydown', key)
  window.addEventListener('pagehide', flushScroll)
  document.addEventListener('visibilitychange', saveWhenHidden)
})
onUnmounted(() => {
  if (fullscreenMode.value === 'reader') exitFullscreen()
  window.removeEventListener('keydown', key)
  window.removeEventListener('pagehide', flushScroll)
  document.removeEventListener('visibilitychange', saveWhenHidden)
})
</script>
<template>
  <section v-if="book" ref="viewport" class="reader-view" tabindex="-1" :style="{'--toolbar-inset': chapterInset + 'px', '--footer-inset': bottomInset + 'px'}">
    <div ref="stage" class="reader-stage" :data-background="preferences.background" :class="['scale-'+preferences.scale, {'with-controls':controls,zoomable, pannable:continuous || zoom.scale.value>1}]"
      :style="{'--page-zoom':zoom.scale.value}" @wheel="zoomable && zoom.wheel($event)"
      @pointerdown="startDrag" @pointermove="drag" @pointerup="finishDrag" @lostpointercapture="dragStart=undefined"
      @touchstart="startSwipe" @touchmove="trackSwipe" @touchcancel="touchStart=undefined; zoom.endPinch()" @touchend="finishSwipe"
      @click="tap" @scrollend="recordScroll">
      <div v-if="resumeFailed" class="page-error" @click.stop>
        <p role="alert">无法读取阅读进度</p>
        <button @click="resumeAttempt++">重新读取进度</button>
      </div>
      <LoadingIndicator v-else-if="!ready && slowResume" immediate label="正在读取阅读进度"/>
      <div v-else-if="ready && pageFailed" class="page-error" @click.stop>
        <p role="alert">无法读取第 {{n}} 页</p>
        <button @click="retryPage">重新加载本页</button>
      </div>
      <div v-else-if="ready && orientationFailed" class="page-error" @click.stop>
        <p role="alert">无法读取页面尺寸</p>
        <button @click="orientationAttempt++">重试</button>
      </div>
      <Webtoon v-else-if="canRender && continuous && pageSizes" ref="webtoon" :key="book.id+':'+fileVersion+':'+order.key"
        :sizes="pageSizes" :webtoon="stripBook" :scale="preferences.continuousScale" :gap="preferences.pageGap" :side-padding="preferences.sidePadding" :page="n" :url="readingURL" :limited="limited" :pdf="!!isPDF" @position="n=$event" @viewed="record(0,$event)"/>
      <EpubPage :bottom-inset="bottomInset" :inset="controls ? chapterInset : 0" ref="epubPage" v-else-if="ready && isEpub" :key="pageURL" :src="pageURL" :page="n" :target="anchorTarget" @jump="jumpToEntry" @load="record" @error="pageFailed=true"/>
      <ComicPage v-else-if="canRender" :key="book.id+':'+fileVersion+':'+readingLayout+':'+order.key"
        :pages="displayedPages" :spread="doublePage" :count="order.count" :url="readingURL" :pdf="isPDF"
        :direction="readingDirection" :animate="preferences.animate"
        :prefetch="!doublePage && !isPDF && prefetch && visible && !explorerOpen && (!limited || !!qualityQuery(next))"
        @load="record()" @error="pageFailed=true"/>
    </div>
    <p v-if="coverNotice" class="reader-toast" role="status">{{coverNotice}}</p>
    <p v-else-if="stripNotice" class="reader-toast" role="status">识别到条漫，已临时切换为竖向滚动</p>
    <p v-if="boundaryBook" class="reader-message boundary-prompt" role="status">{{boundaryBook === 'next' ? '再按一次阅读下一本' : '再按一次阅读上一本'}}</p>
    <dialog ref="shortcutHelp" class="page-explorer" aria-label="快捷键">
      <header>
        <strong>快捷键</strong>
        <button autofocus @click="shortcutHelp?.close()">关闭</button>
      </header>
      <dl class="shortcut-list">
        <template v-for="[keys, action] in shortcuts" :key="keys">
          <dt><kbd>{{keys}}</kbd></dt><dd>{{action}}</dd>
        </template>
      </dl>
    </dialog>
    <PageExplorer ref="explorer" v-if="explorerOpen && detail" :key="book.id+fileVersion" :page="n" :order="order" :book-id="book.id"
      :version="detail.fileVersion" :ads="detail.adPages ?? []" :show-ads="showAds"
      :url="previewURL" :webtoon="stripBook" @close="explorerOpen=false" @select="selectPreview" @saved="adsSaved"/>
    <button ref="controlsButton" class="show-controls" v-if="!controls && !guiding" aria-keyshortcuts="M" @click="toggleControls">显示工具栏</button>
    <template v-if="controls || guiding">
      <nav ref="toolbar" class="reader-top" aria-label="阅读工具栏">
        <RouterLink v-if="returnShelf" :to="returnShelf"><span aria-hidden="true">← </span>{{returnShelfLabel}}</RouterLink>
        <RouterLink v-else-if="list && returnList" :to="returnList" custom v-slot="{href, navigate}">
          <a :href="href" :title="list.name" @click="returnToOrigin($event, returnList, navigate)">← {{list.name}}</a>
        </RouterLink>
        <RouterLink v-else-if="returnDashboard" :to="returnDashboard.location" custom v-slot="{href, navigate}">
          <a :href="href" @click="returnToOrigin($event, returnDashboard.location, navigate)"><span aria-hidden="true">← </span>{{returnDashboard.label}}</a>
        </RouterLink>
        <RouterLink v-else :to="'/book/'+book.id" custom v-slot="{href, navigate}">
          <a :href="href" :title="book.title" @click="returnToOrigin($event, '/book/'+book.id, navigate)">← {{book.title}}</a>
        </RouterLink>
        <span v-if="privateMode">无痕阅读</span>
        <div class="actions">
          <EpubContents v-if="ready && isEpub" :key="book.id" :src="'/api/books/'+book.id+'/contents?v='+fileVersion" :page="n" :fragment="anchorTarget?.fragment" @jump="jumpToEntry"/>
          <button v-if="canRender && !isEpub" aria-keyshortcuts="T" title="页面缩略图 (T)" @click="toggleExplorer" aria-label="缩略图"><Images :size="18"/></button>
          <template v-if="user?.admin && canRender && !isEpub">
            <button aria-label="设为封面" :disabled="!canSetCover" :aria-busy="coverSaving"
              :title="coverPages.length ? '设为封面' : '广告页不能设为封面'"
              :popovertarget="coverPages.length > 1 ? 'cover-pages' : undefined"
              @click="coverPages.length === 1 && useCover(coverPages[0]!)">
              <BookImage :size="18"/>
            </button>
            <div v-if="coverPages.length > 1" ref="coverMenu" id="cover-pages" popover aria-label="选择封面页" @keydown.stop>
              <button v-for="(page, index) in coverPages" :key="page" :disabled="!canSetCover" @click="useCover(page)">
                {{index ? '右页' : '左页'}} · 第 {{page}} 页
              </button>
            </div>
            <button aria-label="跨页识别" :aria-expanded="crossPanel" :aria-busy="crossDetecting" title="识别跨页" @click="crossPanel ? crossPanel=false : detectCrossPages()">↔</button>
          </template>
          <button aria-keyshortcuts="H" title="快捷键 (H)" @click="shortcutHelp?.showModal()" aria-label="快捷键"><Keyboard :size="18"/></button>
          <button aria-keyshortcuts="F" :title="fullscreenMode ? '退出全屏 (F)' : '全屏 (F)'" @click="fullscreen" :aria-label="fullscreenMode ? '退出全屏' : '全屏'"><component :is="fullscreenMode ? Minimize : Maximize" :size="18"/></button>
          <button ref="settingsButton" aria-controls="reader-settings" @keydown.tab="enterPanel" :aria-expanded="settings" aria-keyshortcuts="S" title="阅读设置 (S)" @click="toggleSettings" aria-label="阅读设置"><Settings2 :size="18"/></button>
          <button ref="controlsButton" aria-keyshortcuts="M" @click="toggleControls" aria-label="隐藏工具栏" title="隐藏工具栏 (M)"><EyeOff :size="18"/></button>
        </div>
        <div v-if="crossPanel" class="reader-cross-panel" role="group" aria-label="跨页识别">
          <header><strong>跨页拼接</strong><button @click="crossPanel=false">关闭</button></header>
          <button :disabled="crossDetecting" @click="detectCrossPages">{{crossDetecting?'识别中…':'重新识别本卷'}}</button>
          <p v-if="crossPageError" role="alert">无法读取已确认的跨页组</p>
          <p v-if="crossNotice" role="status">{{crossNotice}}</p>
          <div v-for="item in crossPages" :key="'saved-'+item.firstPage+'-'+item.secondPage" class="cross-candidate saved-cross">
            <span>已确认第 {{item.firstPage}}–{{item.secondPage}} 页 · {{item.direction.toUpperCase()}} · 缺失约 {{item.gap}} px</span>
            <button @click="deleteCrossPage(item)">取消拼接</button>
          </div>
          <div v-for="candidate in crossCandidates" :key="candidate.firstPage+'-'+candidate.secondPage" class="cross-candidate">
            <span>第 {{candidate.firstPage}}–{{candidate.secondPage}} 页 · {{candidate.direction.toUpperCase()}} · 缺失约 {{candidate.gap}} px · {{Math.round(candidate.confidence*100)}}%</span>
            <small v-if="candidate.needsReview">需复核裁切或错位</small>
            <button @click="confirmCrossPage(candidate)">确认拼接</button>
          </div>
        </div>
        <div v-if="settings" id="reader-settings" ref="settingsPanel" class="reader-options" role="group" aria-label="阅读设置" @keydown.esc.stop="dismissSettings">
          <p v-if="preferencesState === 'failed'" role="alert">无法读取阅读设置 <button @click="readPreferences">重新读取设置</button></p>
          <div class="options-title"><strong>阅读设置</strong><button aria-label="关闭阅读设置" title="关闭" @click="dismissSettings"><X :size="20"/></button></div>
          <label>阅读方向
            <select :value="continuous ? 'webtoon' : readingDirection" :disabled="saving || preferencesState !== 'ready'" @change="changePreference('direction',$event)">
              <option value="ltr">从左到右</option><option value="rtl">从右到左</option>
              <option v-if="!isEpub" value="webtoon">竖向滚动</option>
              <option v-if="!isEpub" value="vertical">竖向翻页</option>
            </select>
          </label>
          <label v-if="isZip">阅读画质
            <select v-if="originalScale" disabled><option>原图（原始尺寸）</option></select>
            <select v-else v-model="quality">
              <option value="auto">自动</option>
              <option value="save">省流</option><option value="original">原图</option>
            </select>
          </label>
          <label v-if="!isEpub && !continuous">页面布局
            <select :value="readingLayout" :disabled="saving || preferencesState !== 'ready'" @change="changePreference('layout',$event)">
              <option value="single">单页</option>
              <option value="cover">双页（封面单独显示）</option>
              <option value="paired">双页（从首页配对）</option>
            </select>
          </label>
          <label>缩放
            <select :value="continuous ? preferences.continuousScale : preferences.scale" :disabled="saving || preferencesState !== 'ready'" @change="changePreference(continuous ? 'continuousScale' : 'scale',$event)">
              <option v-for="option in (continuous ? scaleOptions.filter(option=>option.value==='width'||option.value==='original') : scaleOptions)" :key="option.value" :value="option.value">{{option.label}}</option>
            </select>
          </label>
          <div v-if="!isEpub && zoom.scale.value!==1" class="zoom-level">
            <span>画面比例</span>
            <button aria-label="重置缩放" @click="zoom.reset">{{zoom.percent.value}}% · 重置</button>
          </div>
          <label v-if="continuous">两侧留白
            <select :value="preferences.sidePadding" :disabled="saving || preferencesState !== 'ready'" @change="changePreference('sidePadding',$event)">
              <option v-for="padding in sidePaddings" :key="padding" :value="padding">{{padding}}%</option>
            </select>
          </label>
          <label v-if="continuous">页间距
            <select :value="preferences.pageGap" :disabled="saving || preferencesState !== 'ready'" @change="changePreference('pageGap',$event)">
              <option v-for="gap in pageGaps" :key="gap" :value="gap">{{gap}} px</option>
            </select>
          </label>
          <label>背景颜色
            <select :value="preferences.background" :disabled="saving || preferencesState !== 'ready'" @change="changePreference('background',$event)">
              <option value="auto">跟随主题</option>
              <option value="white">白色</option><option value="gray">深灰色</option><option value="black">黑色</option>
            </select>
          </label>
          <div class="option-switches">
            <label v-if="!continuous && !isEpub">翻页动画<input type="checkbox" :checked="preferences.animate" :disabled="saving" @change="changePreference('animate',$event)"></label>
            <label v-if="!continuous && !isEpub">滑动翻页 <input type="checkbox" :checked="preferences.swipe" :disabled="saving" @change="changePreference('swipe',$event)"></label>
            <label title="本次浏览保持全屏，切换应用或标签页后关闭">始终全屏<input type="checkbox" :checked="fullscreenMode === 'session'" @change="changeSessionFullscreen"></label>
          </div>
        </div>
      </nav>
      <footer ref="footer" v-if="ready" class="reader-bottom">
        <RouterLink v-if="siblings?.previous" :to="{path:'/book/'+siblings.previous+'/read',query:readingQuery}" aria-label="阅读上一本" title="阅读上一本"><SkipBack :size="18"/></RouterLink>
        <button ref="previousPageButton" :disabled="!canRender || ((activeCross?.firstPage ? order.ordinal(activeCross.firstPage) : activeSpread?.first) ?? n)===1" @click="move(-1)" aria-label="上一页" title="上一页"><ChevronLeft/></button>
        <PageSlider ref="pageSlider" :key="book.id+fileVersion+order.key" :page="n" :count="order.count" :dir="continuous ? 'ltr' : horizontalDirection"
          :timeline="stripBook && continuous ? webtoon?.timeline : undefined" :estimated="pageSizes?.includes(undefined)"
          :url="isEpub ? undefined : previewBodyURL" :webtoon="stripBook" @jump="goToPage"/>
        <input v-if="editingPage" class="jump-page" aria-label="跳至页码" type="number" inputmode="numeric" min="1" :max="order.count" :value="n"
          ref="jumpInput" @keydown.enter.prevent="submitPage($event.target as HTMLInputElement)" @blur="editingPage=false" @keydown.esc.stop.prevent="editingPage=false; pageSlider?.focus()">
        <button v-else class="page-number" title="跳至页码" aria-label="跳至页码" @click="editingPage=true"><output>{{activeCross ? `${activeCross.firstPage}–${activeCross.secondPage}` : activeSpread && activeSpread.first !== activeSpread.last ? `${activeSpread.first}–${activeSpread.last}` : n}} / {{order.count}}</output></button>
        <button ref="nextPageButton" :disabled="!canRender || ((activeCross?.secondPage ? order.ordinal(activeCross.secondPage) : activeSpread?.last) ?? n)===order.count" @click="move(1)" aria-label="下一页" title="下一页"><ChevronRight/></button>
        <RouterLink v-if="siblings?.next" :to="{path:'/book/'+siblings.next+'/read',query:readingQuery}" aria-label="阅读下一本" title="阅读下一本"><SkipForward :size="18"/></RouterLink>
      </footer>
    </template>
    <BookLoadStatus v-if="error" class="reader-message" :error="error" @retry="refresh"/>
    <p v-else-if="failedSave?.id === book.id && failedSave.page === (activeCross?.secondPage ? order.ordinal(activeCross.secondPage) : activeSpread?.last ?? n) && !privateMode" role="alert" class="reader-message">
      第 {{failedSave.page}} 页的阅读进度保存失败
      <button @click="record(failedSave.block)">重试保存进度</button>
      <button @click="failedSave=undefined">关闭</button>
    </p>
    <p v-else-if="preferenceSaveFailed" role="alert" class="reader-message">无法保存阅读设置 <button @click="preferenceSaveFailed=false">关闭</button></p>
    <p v-else-if="message" role="status" class="reader-message">{{message}} <button @click="message=''">关闭</button></p>
    <p v-else-if="navigationFailed" role="alert" class="reader-message">无法加载书单导航
      <button @click="navigationAttempt++">重新加载书单导航</button>
      <button @click="navigationFailed=false">关闭</button>
    </p>
  </section>
  <BookLoadStatus v-else :error="error" @retry="refresh"/>
</template>
<style scoped>
.reader-view{position:fixed;inset:0;background:var(--bg-canvas);color:var(--text-primary);z-index:5}
.reader-stage{height:100%;overflow:auto;text-align:center;overscroll-behavior:contain;background:var(--bg-canvas)}
.reader-stage.zoomable{touch-action:pan-x pan-y;overflow-anchor:none}
.reader-stage.pannable{cursor:grab}
.reader-stage.pannable:active{cursor:grabbing}
.reader-stage[data-background=black]{background:black;color:#eee}
.reader-stage[data-background=gray]{background:#212121;color:#eee}
.reader-stage[data-background=white]{background:white;color:#212121}
.page-error p{color:inherit}
.page-explorer{width:min(38rem,calc(100% - 2rem));max-height:calc(100% - 2rem);padding:1rem;border:0;border-radius:12px;color:var(--text-primary);background:var(--bg-surface)}
.page-explorer::backdrop{background:#0009}
.page-explorer header,.page-explorer footer{display:flex;justify-content:space-between;align-items:center;gap:.5rem;padding:0}
.page-explorer header{position:sticky;top:0;height:auto;background:inherit;padding-bottom:.5rem}
.shortcut-list{display:grid;grid-template-columns:minmax(0,max-content) 1fr;gap:.6rem 1rem;margin-bottom:0}
.shortcut-list dd{margin:0}
.reader-stage img{vertical-align:top}
.page-error{position:absolute;top:50%;left:50%;transform:translate(-50%,-50%);text-align:center}
.reader-top,.reader-bottom,.reader-options,.reader-message{position:absolute;background:var(--bg-surface)}
.reader-top{inset:0 0 auto;gap:8px}
.reader-top .actions {gap:4px}
#cover-pages {position:fixed;inset:var(--toolbar-inset) 10px auto auto;margin:0;padding:5px;color:var(--text-primary);background:var(--bg-surface);border:1px solid var(--border-strong);border-radius:var(--radius-md);box-shadow:var(--shadow-lg)}
#cover-pages:is(:popover-open,.\:popover-open) {display:flex;gap:4px}
#cover-pages button {min-height:40px}
.reader-top .actions > button[aria-busy=true] {color:var(--accent)}
.reader-top .actions > button {padding:0;width:40px;height:40px;background:transparent;border-color:transparent}
.reader-top .actions > button:is(:hover,[aria-expanded=true]) {color:var(--accent);background:var(--accent-soft)}
.reader-cross-panel{position:absolute;right:8px;top:calc(100% + 4px);z-index:2;width:min(430px,calc(100vw - 16px));max-height:calc(100dvh - 100% - 8px);overflow:auto;padding:10px 12px;background:var(--bg-surface);border:1px solid var(--border-strong);border-radius:var(--radius-md);box-shadow:var(--shadow-lg);font-size:13px}
.reader-cross-panel header{display:flex;justify-content:space-between;align-items:center;margin-bottom:8px}
.reader-cross-panel header button{background:transparent;border:0;color:var(--text-secondary)}
.reader-cross-panel>button{min-height:34px}
.cross-candidate{display:grid;gap:3px;padding:8px 0;border-top:1px solid var(--border-subtle)}
.cross-candidate small{color:var(--warning)}
.cross-candidate button{justify-self:start;min-height:32px}
.saved-cross{color:var(--text-secondary)}
.reader-bottom {justify-content:center;padding:8px;border-top:1px solid var(--border-subtle)}
.reader-bottom input {accent-color:var(--accent)}
.reader-top > a {min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.reader-top > span,.reader-top .actions {flex-shrink:0}
.reader-bottom{inset:auto 0 0;gap:4px;padding-bottom:max(8px,env(safe-area-inset-bottom))}
.reader-bottom :is(button,a){display:grid;place-items:center;min-width:40px;height:40px;padding:0;background:transparent;border-color:transparent;color:inherit}
.reader-bottom :is(button,a):hover{color:var(--accent);background:var(--accent-soft)}
.reader-bottom .page-number,.reader-bottom .jump-page{font-variant-numeric:tabular-nums;min-width:72px;white-space:nowrap;padding:0 4px}
.reader-bottom .jump-page{width:76px;height:40px;text-align:center}
.reader-options{
  right:8px;top:calc(100% + 4px);z-index:1;
  width:min(324px,calc(100vw - 16px));max-height:calc(100dvh - 100% - 8px);
  display:grid;gap:3px;padding:6px 12px 8px;
  overflow-y:auto;overscroll-behavior:contain;
  font-size:13.5px;border:1px solid var(--border-strong);
  border-radius:var(--radius-md);box-shadow:var(--shadow-lg)
}
.options-title,.reader-options label,.zoom-level{display:flex;align-items:center;justify-content:space-between;gap:8px;min-height:34px}
.zoom-level button{width:66%;min-height:34px;padding:3px;color:var(--accent);background:var(--accent-soft);border:0}
.options-title{font-size:15px;margin-bottom:2px}
.options-title button{background:transparent;border:0;padding:4px;width:32px;height:32px;min-height:0;color:var(--text-secondary)}
.options-title button:hover{background:var(--bg-hover);color:var(--text-primary)}
.reader-options select{width:66%;max-width:none;min-width:0;height:34px;padding:3px 8px}
.option-switches{display:grid;grid-template-columns:repeat(auto-fit,minmax(122px,1fr));gap:0 16px;border-top:1px solid var(--border-subtle);padding-top:5px;margin-top:3px}
.option-switches label{cursor:pointer}
.option-switches input{appearance:none;margin:0;padding:3px;width:34px;height:20px;border:0;border-radius:12px;background:#505664;cursor:pointer}
.option-switches input:before{display:block;content:"";background:white;width:14px;height:14px;border-radius:50%;transition:transform .14s var(--ease-out)}
.option-switches input:checked{background:var(--accent)}
.option-switches input:checked:before{background:var(--bg-surface)}
.option-switches input:checked:before{transform:translateX(14px)}
@media(pointer:coarse){.reader-options label,.reader-options select{min-height:40px}}
.reader-message{left:10px;max-width:calc(100% - 20px);overflow-wrap:anywhere;bottom:max(8px,var(--footer-inset));margin:0;padding:8px}
.boundary-prompt{pointer-events:none}
.reader-toast{position:absolute;top:max(16px,env(safe-area-inset-top));left:50%;transform:translateX(-50%);margin:0;padding:8px 14px;width:max-content;max-width:94%;border-radius:20px;background:#17191ded;color:#fff;font-size:14px;line-height:1.5;box-shadow:0 2px 12px #0003;pointer-events:none}
.with-controls + .reader-toast{top:var(--toolbar-inset)}
.show-controls{position:absolute;left:8px;top:8px;opacity:0;pointer-events:none}
.show-controls:focus-visible{opacity:1;pointer-events:auto}
@media (max-width:600px) {
  .reader-top {
    display:grid;
    grid-template-columns:minmax(0,1fr) auto;
    height:auto;
    padding:6px 10px;
    gap:2px 8px;
  }
  .reader-top > a {padding:6px 0}
  .reader-top .actions {grid-column:1 / -1;justify-content:space-between;flex-wrap:wrap}
  .reader-top button,.reader-bottom button {padding:7px;min-height:40px}
  .reader-bottom {gap:0;padding-inline:4px}
  .reader-bottom :is(button,a){min-width:36px}
  .reader-bottom .page-number{font-size:13px}
}
@media (min-width:480px) and (max-width:600px) and (orientation:landscape) {
  .reader-top {display:flex;align-items:center;justify-content:space-between}
}
</style>
