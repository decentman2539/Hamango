<script setup lang="ts">
import PageExplorer from './PageExplorer.vue'
import ComicPage from './ComicPage.vue'
import {vCancelImage} from './cancelImage'
import {X, ChevronLeft, ChevronRight, SkipBack, SkipForward, Images, Keyboard, Maximize, Minimize, Settings2, EyeOff} from '@lucide/vue'
import {computed,nextTick,ref,watch,onMounted,onUnmounted} from 'vue'
import {onBeforeRouteLeave,onBeforeRouteUpdate,useRoute,useRouter,type RouteLocationRaw} from 'vue-router'
import {useShelfReturn} from './shelfScroll'
import Webtoon from './Webtoon.vue'
import RenderedImage from './RenderedImage.vue'
import EpubPage from './EpubPage.vue'
import EpubContents from './EpubContents.vue'
import BookLoadStatus from './BookLoadStatus.vue'
import {useBookDetail} from './bookDetail'
import {useReadingQuality} from './readingQuality'
import {waitForProgress,writeProgress} from './readStatus'
import {completedScan,message} from './library'
const route=useRoute(), router=useRouter(), n=ref(1)
const {book,detail,isEpub,fileVersion,imageURL,error,refresh}=useBookDetail()
const pageURL = computed(() => imageURL(n.value))
const privateMode=computed(()=>route.query.incognito==='true')
const returnShelf = useShelfReturn()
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
watch(() => book.value?.pages, pages => {
  if (pages && n.value > pages) n.value = pages
})
watch(n,page=>{if(anchorTarget.value?.page!==page)anchorTarget.value=undefined})
const pageFailed = ref(false)
watch([book, n], () => { pageFailed.value = false })
const ready=ref(false)
const resumeFailed = ref(false)
const slowResume = ref(false)
const resumeAttempt = ref(0)
watch([() => book.value?.id,privateMode,resumeAttempt],async ([id,incognito],_,cleanup)=>{
 const request = new AbortController()
 slowResume.value = false
 const timer = window.setTimeout(() => { slowResume.value = true }, 400)
 cleanup(() => { request.abort(); window.clearTimeout(timer) })
 resumeFailed.value=false
 ready.value=false
 anchorTarget.value=undefined
 try{
  if(!id || !book.value)return
  let page=1
  const history = router.options.history
  const preview = history.state.previewPage
  if (typeof preview === 'number' && Number.isInteger(preview) && preview >= 1 && preview <= book.value.pages) {
   // A preview sets the initial page once. Reloading should resume the latest progress.
   history.replace(route.fullPath, {previewPage:null})
   page=preview
  } else if(!incognito){
   await waitForProgress(id)
   if(request.signal.aborted)return
   const response=await fetch('/api/books/'+id+'/progress?location=true', {signal:request.signal})
   if(!response.ok)throw Error()
   const position=await response.json()
   page=position.page
   if(!request.signal.aborted && position.block>0)anchorTarget.value={page,fragment:'',block:position.block}
  }
  if(!request.signal.aborted){n.value=page;ready.value=true}
 }catch{if(!request.signal.aborted)resumeFailed.value=true}
 finally{window.clearTimeout(timer)}
},{immediate:true})
function move(delta: number, repeat?: boolean) {
  if (!book.value || !canRender.value || preferencesState.value === 'loading') return
  const group = activeSpread.value
  const target = group ? (delta < 0 ? group.first - 1 : group.last + 1) : n.value + delta
  if (target >= 1 && target <= book.value.pages) {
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
function record(block=0, page=activeSpread.value?.last ?? n.value){
 if (!isEpub.value && ready.value) displayedPage.value = imageURL(page)
 const b=book.value
 if(!b||privateMode.value||!ready.value||(!isEpub.value && preferencesState.value === 'loading'))return
 const attempt = ++latestRecord
 failedSave.value = undefined
 recordedScrollTop = stage.value?.scrollTop
 void writeProgress(b.id, {
   method:'PUT', headers:{'Content-Type':'application/json'}, keepalive:true, body:JSON.stringify({page,block})
 }, '?location=true').catch(() => {
   if (book.value?.id === b.id && attempt !== latestRecord) return
   if (viewport.value && book.value?.id === b.id && (activeSpread.value?.last ?? n.value) === page && !privateMode.value) {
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
interface Preferences { animate:boolean; alwaysFullscreen:boolean; pageGap: number; sidePadding: number; layout: Layout; pagedLayout: typeof pagedLayouts[number]; background:'black'|'gray'|'white'; direction: Direction; scale: Scale; continuousScale: 'width' | 'original'; swipe: boolean }
const preferences = ref<Preferences>({ animate:false, alwaysFullscreen:false, layout: 'single', pagedLayout: 'single', direction: 'ltr', scale: 'screen', continuousScale: 'width', pageGap: 0, sidePadding: 0, swipe: false, background:'black' })
const settings = ref(false)
const settingsButton = ref<HTMLButtonElement>()

function dismissSettings() {
  settings.value = false
  settingsButton.value?.focus()
}
const controls = ref(false)
const saving = ref(false)
const preferenceSaveFailed = ref(false)
const volumeDirection = ref<Direction>()
const volumeLayout = ref<Layout>()
watch(() => route.params.id, () => {
  volumeDirection.value = undefined
  volumeLayout.value = undefined
})
const seriesDirection = computed(() => detail.value?.readingDirection)
const readingDirection = computed(() => {
  const series = seriesDirection.value
  const direction = volumeDirection.value ?? (series && series !== 'webtoon' ? series : preferences.value.direction)
  return isEpub.value && direction === 'vertical' ? 'ltr' : direction
})
const readingLayout = computed(() => volumeLayout.value ??
  (seriesDirection.value === 'webtoon' ? 'webtoon' : preferences.value.layout))
function changeDirection(direction: Direction, leaveContinuous = false) {
  if (saving.value || preferencesState.value !== 'ready') return
  if (seriesDirection.value) {
    volumeDirection.value = direction
    if (leaveContinuous) volumeLayout.value = preferences.value.pagedLayout
    return
  }
  return savePreferences(leaveContinuous ? {direction, layout: preferences.value.pagedLayout} : {direction})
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
    if (preferences.value.alwaysFullscreen && viewport.value && !document.fullscreenElement && navigator.userActivation.isActive) void fullscreen()
  } catch {
    preferencesState.value = 'failed'
  }
}

const isPDF = computed(() => detail.value?.format === 'pdf')
const continuous = computed(() => !isEpub.value && readingLayout.value === 'webtoon')
const {quality, save, limited, prefetch} = useReadingQuality(pageURL)
const supportsQuality = computed(() => detail.value?.format === 'zip')
const originalScale = computed(() => (continuous.value ? preferences.value.continuousScale : preferences.value.scale) === 'original')
const reduced = computed(() => supportsQuality.value && !originalScale.value && save.value)
const readingURL = (page:number) => imageURL(page) + (reduced.value ? '&quality=save' : '')
watch(reduced, () => { pageFailed.value = false })
const vertical = computed(() => !isEpub.value && !continuous.value && readingDirection.value === 'vertical')
const horizontalDirection = computed(() => readingDirection.value === 'rtl' ? 'rtl' : 'ltr')
const doublePage = computed(() => !isEpub.value && ['cover', 'paired'].includes(readingLayout.value))
const needsSizes = computed(() => doublePage.value || continuous.value)
const pageSizes = ref<{width:number; height:number}[]>()
const webtoon = ref<InstanceType<typeof Webtoon>>()
function goToPage(page:number) {
  if (continuous.value) webtoon.value?.jump(page)
  else n.value = page
}
const orientationFailed = ref(false)
const orientationAttempt = ref(0)
watch([() => book.value?.id, () => book.value?.pages, fileVersion, needsSizes, orientationAttempt],
  async ([id, count, version, enabled], _, cleanup) => {
    pageSizes.value = undefined
    orientationFailed.value = false
    if (!id || !enabled) return
    const request = new AbortController()
    cleanup(() => request.abort())
    try {
      const response = await fetch(`/api/books/${id}/page-sizes?v=${version}`, {signal: request.signal})
      if (!response.ok) throw Error()
      const pages: {width: number; height: number}[] = await response.json()
      if (pages.length !== count) throw Error()
      if (!request.signal.aborted) pageSizes.value = pages
    } catch {
      if (!request.signal.aborted) orientationFailed.value = true
    }
  }, {immediate: true})

const canRender = computed(() => ready.value && preferencesState.value !== 'loading' && (!needsSizes.value || pageSizes.value !== undefined))
interface Spread {first: number; last: number; blank?: 'before' | 'after'}
const spreadByPage = computed(() => {
  const pages = pageSizes.value?.map(({width, height}) => width <= 0 || height <= 0 || width > height)
  if (!doublePage.value || !pages) return []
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
const spreadKey = computed(() => `${book.value?.id}:${fileVersion.value}:${readingLayout.value}:${activeSpread.value?.first}:${activeSpread.value?.last}:${reduced.value}`)
const displayedPages = computed(() => {
  const group = activeSpread.value
  if (!group) return []
  if (group.first !== group.last) return [group.first, group.last]
  if (group.blank === 'before') return [0, group.first]
  if (group.blank === 'after') return [group.first, 0]
  return [group.first]
})
const loadedPages = new Set<number>()
watch([spreadKey, pageFailed], () => loadedPages.clear(), {flush:'sync'})
function spreadLoaded(page: number) {
  const group = activeSpread.value
  if (!group || page < group.first || page > group.last || pageFailed.value || loadedPages.has(page)) return
  loadedPages.add(page)
  if (loadedPages.size === group.last - group.first + 1) record()
}
function spreadImage(event: Event, page: number) {
  const image = event.currentTarget as HTMLImageElement
  if (!image.isConnected || image.getAttribute('src') !== readingURL(page)) return
  if (event.type === 'error') pageFailed.value = true
  else spreadLoaded(page)
}

const scaleOptions = [
  {value:'screen', label:'适应屏幕'}, {value:'width', label:'适应宽度'}, {value:'height', label:'适应高度'}, {value:'original', label:'原始尺寸'}
] as const

async function changeLayout(layout: Layout) {
  if (saving.value || preferencesState.value !== 'ready' || layout === readingLayout.value) return
  if (seriesDirection.value === 'webtoon') volumeLayout.value = layout
  else await savePreferences({layout})
}

async function changePreference(key: keyof Preferences, event: Event) {
  const input = event.target as HTMLInputElement | HTMLSelectElement
  const value = input instanceof HTMLInputElement ? input.checked : input.value
  const hadFocus = document.activeElement === input
  if (key === 'alwaysFullscreen' && Boolean(value) !== !!document.fullscreenElement) void fullscreen()
  if (key === 'direction') await changeDirection(value as Direction)
  else if (key === 'layout') await changeLayout(value as Layout)
  else if (key === 'pageGap' || key === 'sidePadding') await savePreferences({[key]: Number(value)})
  else await savePreferences({[key]: value})
  if (input instanceof HTMLInputElement) input.checked = Boolean(preferences.value[key])
  else input.value = String(key === 'direction' ? readingDirection.value : key === 'layout' ? readingLayout.value : preferences.value[key])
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
  if (!controls.value) settings.value = false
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
let touchStart: SwipePoint | undefined
let dragStart: PointerEvent | undefined
let suppressClick = false
function canSwipe(el: HTMLElement) {
  if (!preferences.value.swipe || continuous.value || isEpub.value || !canRender.value || pageFailed.value) return false
  if (el.scrollWidth > el.clientWidth || (window.visualViewport?.scale ?? 1) > 1) return false
  return !vertical.value || el.scrollHeight <= el.clientHeight + 1
}
function turnBySwipe(start: SwipePoint, end: SwipePoint) {
  const dx = end.clientX - start.clientX
  const dy = end.clientY - start.clientY
  const distance = vertical.value ? dy : dx
  const crossDistance = vertical.value ? dx : dy
  if (Math.abs(distance) < Math.max(48, Math.abs(crossDistance) * 2)) return false
  turnSide(distance < 0 ? 1 : -1, false)
  return true
}
function startDrag(event: PointerEvent) {
  suppressClick = false
  if (event.pointerType === 'touch' || !event.isPrimary || event.button !== 0) return
  const surface = event.currentTarget as HTMLElement
  if (!canSwipe(surface)) return
  // Keep the gesture on the reader instead of starting a native image drag.
  event.preventDefault()
  surface.setPointerCapture(event.pointerId)
  dragStart = event
}
function finishDrag(event: PointerEvent) {
  const start = dragStart
  if (!start || start.pointerId !== event.pointerId) return
  dragStart = undefined
  // A pointerup can also synthesize a click in the opposite page-turn zone.
  suppressClick = Math.hypot(event.clientX - start.clientX, event.clientY - start.clientY) > 6
  if (suppressClick) turnBySwipe(start, event)
}
function startSwipe(event: TouchEvent) {
  touchStart = undefined
  if (event.touches.length === 1 && canSwipe(event.currentTarget as HTMLElement)) touchStart = event.touches[0]
}
function trackSwipe(event: TouchEvent) {
  if (event.touches.length !== 1) touchStart = undefined
  if (vertical.value && touchStart && event.cancelable) event.preventDefault()
}
function finishSwipe(event: TouchEvent) {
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
  const bounds = surface.getBoundingClientRect()
  const position = vertical.value ? (event.clientY - bounds.top) / bounds.height : (event.clientX - bounds.left) / bounds.width
  if (position < 0.3) turnSide(-1, false)
  else if (position > 0.7) turnSide(1, false)
  else toggleControls()
}

const explorerOpen = ref(false)
const visible = ref(!document.hidden)
watch([displayedPage, pageURL, explorerOpen, visible, pageFailed, limited], ([displayed], _, cleanup) => {
  const page = activeSpread.value?.last ?? n.value
  if (displayed !== imageURL(page) || explorerOpen.value || !visible.value || pageFailed.value || limited.value) return
  const request = new AbortController()
  const timer = window.setTimeout(() => {
    void fetch(displayed+'&warm=1', {signal:request.signal, priority:'low'}).catch(() => {})
  }, 700)
  cleanup(() => { window.clearTimeout(timer); request.abort() })
})
function toggleExplorer() {
  if (canRender.value && !isEpub.value) explorerOpen.value = !explorerOpen.value
}
function selectPreview(page:number) {
  explorerOpen.value = false
  goToPage(page)
}
watch(() => route.params.id, () => { explorerOpen.value = false })

const shortcutHelp = ref<HTMLDialogElement>()
const shortcuts = computed(() => [
  [vertical.value ? '↑ / ↓' : '← / →', '翻页'],
  ...(continuous.value ? [['↑ / ↓', '滚动页面'], ['Space / PageUp / PageDown', '按屏滚动'], ['N', '切换页间距'], ['P', '切换两侧留白']] : []),
  ...(!continuous.value && !isEpub.value ? [['Space / PageDown / PageUp', '整页翻阅']] : []),
  ['Home / End', '首页 / 末页'],
  [isEpub.value ? 'L / R' : 'L / R / V', '切换阅读方向'],
  ...(!isEpub.value && !continuous.value ? [['W', '进入连续滚动'], ['D', '切换翻页布局']] : []),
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
    if (pressed === 't' && !event.repeat) toggleExplorer()
    return
  }
  if (settings.value && pressed !== 'Escape' && pressed !== 's') return
  if (event.target === pageSlider.value) {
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
        void changeDirection(direction, continuous.value)
      }
      break
    }
    case 'w':
      if (isEpub.value || continuous.value) return
      if (!event.repeat) void changeLayout('webtoon')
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
    case 'ArrowDown':
    case 'ArrowUp': {
      const step = pressed === 'ArrowDown' ? 1 : -1
      if (vertical.value) move(step, event.repeat)
      else if (continuous.value) scrollContinuous(step < 0, event.repeat, 80)
      else return
      break
    }
    case 'ArrowRight': if (vertical.value) return; turnSide(1, event.repeat); break
    case 'ArrowLeft': if (vertical.value) return; turnSide(-1, event.repeat); break
    case 'Home': goToPage(1); break
    case 'End': if (book.value) goToPage(book.value.pages); break
    case 'Escape':
      boundaryBook.value = undefined
      if (settings.value) dismissSettings()
      if (!controls.value) void toggleControls()
      break
    default: return
  }
  event.preventDefault()
}
function enterPreferredFullscreen() {
  if (preferencesState.value !== 'ready') return
  window.removeEventListener('pointerup', enterPreferredFullscreen)
  if (preferences.value.alwaysFullscreen && !document.fullscreenElement) void fullscreen()
}
const isFullscreen = ref(false)
function updateFullscreen() {
  isFullscreen.value = !!viewport.value && document.fullscreenElement === viewport.value
}
async function fullscreen() {
  try {
    if (document.fullscreenElement) await document.exitFullscreen()
    else await viewport.value?.requestFullscreen()
  } catch { message.value = '当前浏览器无法切换全屏' }
}

const previousPageButton = ref<HTMLButtonElement>()
const nextPageButton = ref<HTMLButtonElement>()
const editingPage = ref(false)
const jumpInput = ref<HTMLInputElement>()
watch(jumpInput, input => input?.select(), {flush:'post'})
function submitPage(input:HTMLInputElement) {
  editingPage.value = false
  if (input.value && input.validity.valid) goToPage(input.valueAsNumber)
  pageSlider.value?.focus({preventScroll:true})
}
const pageSlider = ref<HTMLInputElement>()
watch(n, page => {
  if (!continuous.value) stage.value?.scrollTo(0, 0)
  const focused = document.activeElement
  if ((page === 1 && focused === previousPageButton.value) ||
      (page === book.value?.pages && focused === nextPageButton.value)) {
    pageSlider.value?.focus({preventScroll:true})
  }
})
function saveWhenHidden() {
  visible.value = !document.hidden
  if (document.visibilityState === 'hidden') flushScroll()
}
onMounted(() => {
  readPreferences()
  window.addEventListener('pointerup', enterPreferredFullscreen)
  window.addEventListener('keydown', key)
  window.addEventListener('pagehide', flushScroll)
  document.addEventListener('visibilitychange', saveWhenHidden)
  document.addEventListener('fullscreenchange', updateFullscreen)
})
onUnmounted(() => {
  window.removeEventListener('pointerup', enterPreferredFullscreen)
  window.removeEventListener('keydown', key)
  window.removeEventListener('pagehide', flushScroll)
  document.removeEventListener('visibilitychange', saveWhenHidden)
  document.removeEventListener('fullscreenchange', updateFullscreen)
})
</script>
<template>
  <section v-if="book" ref="viewport" class="reader-view" tabindex="-1" :style="{'--toolbar-inset': chapterInset + 'px', '--footer-inset': bottomInset + 'px'}">
    <div ref="stage" class="reader-stage" :data-background="preferences.background" :class="['scale-'+preferences.scale, {'with-controls':controls,'animate-turn':preferences.animate}]"
      @pointerdown="startDrag" @pointerup="finishDrag" @lostpointercapture="dragStart=undefined"
      @touchstart.passive="startSwipe" @touchmove="trackSwipe" @touchcancel="touchStart=undefined" @touchend="finishSwipe"
      @click="tap" @scrollend="recordScroll">
      <div v-if="resumeFailed" class="page-error" @click.stop>
        <p role="alert">无法读取阅读进度</p>
        <button @click="resumeAttempt++">重新读取进度</button>
      </div>
      <span v-else-if="!ready && slowResume" role="status" class="render-status">正在读取阅读进度…</span>
      <div v-else-if="ready && pageFailed" class="page-error" @click.stop>
        <p role="alert">无法读取第 {{n}} 页</p>
        <button @click="retryPage">重新加载本页</button>
      </div>
      <div v-else-if="ready && orientationFailed" class="page-error" @click.stop>
        <p role="alert">无法读取页面尺寸</p>
        <button @click="orientationAttempt++">重试</button>
      </div>
      <Webtoon v-else-if="canRender && continuous && pageSizes" ref="webtoon" :key="book.id+':'+fileVersion"
        :sizes="pageSizes" :scale="preferences.continuousScale" :gap="preferences.pageGap" :side-padding="preferences.sidePadding" :page="n" :url="readingURL" :limited="limited" :pdf="!!isPDF" @position="n=$event" @viewed="record(0,$event)"/>
      <div v-else-if="canRender && activeSpread" :key="spreadKey" class="spread" :dir="horizontalDirection" :class="{'two-slots': displayedPages.length === 2}">
        <div v-for="page in displayedPages" :key="page" class="spread-slot">
          <RenderedImage v-if="page && isPDF" :src="imageURL(page)" :alt="'第 '+page+' 页'" @load="spreadLoaded(page)" @error="pageFailed=true"/>
          <img v-else-if="page" v-cancel-image :src="readingURL(page)" :alt="'第 '+page+' 页'" @load="spreadImage($event,page)" @error="spreadImage($event,page)">
        </div>
      </div>
      <EpubPage :bottom-inset="bottomInset" :inset="controls ? chapterInset : 0" ref="epubPage" v-else-if="ready && isEpub" :key="pageURL" :src="pageURL" :page="n" :target="anchorTarget" @jump="jumpToEntry" @load="record" @error="pageFailed=true"/>
      <RenderedImage v-else-if="canRender && isPDF" :key="pageURL"
        :src="pageURL" :alt="'第 '+n+' 页'" @load="record()" @error="pageFailed=true"/>
      <ComicPage v-else-if="canRender" :key="book.id+':'+fileVersion"
        :page="n" :count="book.pages" :url="readingURL" :prefetch="prefetch && visible && !explorerOpen && (!limited || reduced)" @load="record()" @error="pageFailed=true"/>
    </div>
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
    <PageExplorer v-if="explorerOpen" :page="n" :count="book.pages" :url="imageURL" @close="explorerOpen=false" @select="selectPreview"/>
    <button ref="controlsButton" class="show-controls" v-if="!controls" aria-keyshortcuts="M" @click="toggleControls">显示工具栏</button>
    <template v-if="controls">
      <nav ref="toolbar" class="reader-top" aria-label="阅读工具栏">
        <RouterLink v-if="returnShelf" :to="returnShelf"><span aria-hidden="true">← </span>{{returnShelf.startsWith('/search?') ? '返回搜索' : '返回书架'}}</RouterLink>
        <RouterLink v-else-if="list && returnList" :to="returnList" custom v-slot="{href, navigate}">
          <a :href="href" :title="list.name" @click="returnToOrigin($event, returnList, navigate)">← {{list.name}}</a>
        </RouterLink>
        <RouterLink v-else-if="returnDashboard" :to="returnDashboard.location" custom v-slot="{href, navigate}">
          <a :href="href" @click="returnToOrigin($event, returnDashboard.location, navigate)"><span aria-hidden="true">← </span>{{returnDashboard.label}}</a>
        </RouterLink>
        <RouterLink v-else :title="book.title" :to="'/book/'+book.id">← {{book.title}}</RouterLink>
        <span v-if="privateMode">无痕阅读</span>
        <div class="actions">
          <EpubContents v-if="ready && isEpub" :key="book.id" :src="'/api/books/'+book.id+'/contents?v='+fileVersion" :page="n" :fragment="anchorTarget?.fragment" @jump="jumpToEntry"/>
          <button v-if="canRender && !isEpub" aria-keyshortcuts="T" title="页面缩略图 (T)" @click="toggleExplorer" aria-label="缩略图"><Images :size="18"/></button>
          <button aria-keyshortcuts="H" title="快捷键 (H)" @click="shortcutHelp?.showModal()" aria-label="快捷键"><Keyboard :size="18"/></button>
          <button aria-keyshortcuts="F" :title="isFullscreen ? '退出全屏 (F)' : '全屏 (F)'" @click="fullscreen" :aria-label="isFullscreen ? '退出全屏' : '全屏'"><component :is="isFullscreen ? Minimize : Maximize" :size="18"/></button>
          <button ref="settingsButton" :aria-expanded="settings" aria-keyshortcuts="S" title="阅读设置 (S)" @click="toggleSettings" aria-label="阅读设置"><Settings2 :size="18"/></button>
          <button ref="controlsButton" aria-keyshortcuts="M" @click="toggleControls" aria-label="隐藏工具栏" title="隐藏工具栏 (M)"><EyeOff :size="18"/></button>
        </div>
        <div v-if="settings" class="reader-options" @keydown.esc.stop="dismissSettings">
          <p v-if="preferencesState === 'failed'" role="alert">无法读取阅读设置 <button @click="readPreferences">重新读取设置</button></p>
          <div class="options-title"><strong>阅读设置</strong><button aria-label="关闭阅读设置" title="关闭" @click="dismissSettings"><X :size="20"/></button></div>
          <strong>常规</strong>
          <label v-if="!continuous">阅读方向
            <select :value="readingDirection" :disabled="saving || preferencesState !== 'ready'" @change="changePreference('direction',$event)">
              <option value="ltr">从左到右</option><option value="rtl">从右到左</option><option v-if="!isEpub" value="vertical">竖向翻页</option>
            </select>
          </label>
          <label v-if="!continuous && !isEpub">页面过渡动画<input type="checkbox" :checked="preferences.animate" :disabled="saving" @change="changePreference('animate',$event)"></label>
          <label v-if="!continuous && !isEpub">滑动翻页 <input type="checkbox" :checked="preferences.swipe" :disabled="saving" @change="changePreference('swipe',$event)"></label>
          <label>始终全屏<input type="checkbox" :checked="preferences.alwaysFullscreen" :disabled="saving" @change="changePreference('alwaysFullscreen',$event)"></label>
          <strong>显示</strong>
          <label v-if="supportsQuality">阅读画质
            <select v-model="quality" :disabled="originalScale">
              <option value="auto">自动</option><option value="save">省流</option><option value="original">原图</option>
            </select>
          </label>
          <label v-if="!isEpub">页面布局
            <select :value="readingLayout" :disabled="saving || preferencesState !== 'ready'" @change="changePreference('layout',$event)">
              <option value="single">单页</option>
              <option value="cover">双页（封面单独显示）</option>
              <option value="paired">双页（从首页配对）</option>
              <option value="webtoon">连续滚动</option>
            </select>
          </label>
          <label>缩放
            <select :value="continuous ? preferences.continuousScale : preferences.scale" :disabled="saving || preferencesState !== 'ready'" @change="changePreference(continuous ? 'continuousScale' : 'scale',$event)">
              <option v-for="option in (continuous ? scaleOptions.filter(option=>option.value==='width'||option.value==='original') : scaleOptions)" :key="option.value" :value="option.value">{{option.label}}</option>
            </select>
          </label>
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
              <option value="white">白色</option><option value="gray">深灰色</option><option value="black">黑色</option>
            </select>
          </label>
        </div>
      </nav>
      <footer ref="footer" v-if="ready" class="reader-bottom">
        <RouterLink v-if="siblings?.previous" :to="{path:'/book/'+siblings.previous+'/read',query:readingQuery}" aria-label="阅读上一本" title="阅读上一本"><SkipBack :size="18"/></RouterLink>
        <button ref="previousPageButton" :disabled="!canRender || (activeSpread?.first ?? n)===1" @click="move(-1)" aria-label="上一页" title="上一页"><ChevronLeft/></button>
        <input ref="pageSlider" aria-label="页码" type="range" min="1" :max="book.pages" :value="n" @input="goToPage(Number(($event.target as HTMLInputElement).value))" :dir="continuous ? 'ltr' : horizontalDirection">
        <input v-if="editingPage" class="jump-page" aria-label="跳至页码" type="number" inputmode="numeric" min="1" :max="book.pages" :value="n"
          ref="jumpInput" @keydown.enter.prevent="submitPage($event.target as HTMLInputElement)" @blur="editingPage=false" @keydown.esc="editingPage=false">
        <button v-else class="page-number" title="跳至页码" aria-label="跳至页码" @click="editingPage=true"><output>{{activeSpread && activeSpread.first !== activeSpread.last ? `${activeSpread.first}–${activeSpread.last}` : n}} / {{book.pages}}</output></button>
        <button ref="nextPageButton" :disabled="!canRender || (activeSpread?.last ?? n)===book.pages" @click="move(1)" aria-label="下一页" title="下一页"><ChevronRight/></button>
        <RouterLink v-if="siblings?.next" :to="{path:'/book/'+siblings.next+'/read',query:readingQuery}" aria-label="阅读下一本" title="阅读下一本"><SkipForward :size="18"/></RouterLink>
      </footer>
    </template>
    <BookLoadStatus v-if="error" class="reader-message" :error="error" @retry="refresh"/>
    <p v-else-if="failedSave?.id === book.id && failedSave.page === (activeSpread?.last ?? n) && !privateMode" role="alert" class="reader-message">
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
.reader-view{position:fixed;inset:0;background:#080808;z-index:5}
.reader-stage{height:100%;overflow:auto;text-align:center;overscroll-behavior:contain}
.reader-stage{background:black;color:#eee}
.reader-stage[data-background=gray]{background:#212121}
.reader-stage[data-background=white]{background:white;color:#212121}
.reader-stage :deep(.render-status){display:grid;height:100%;place-items:center}
.page-error p{color:inherit}
.page-explorer{width:min(38rem,calc(100% - 2rem));max-height:calc(100% - 2rem);padding:1rem;border:0;border-radius:12px;color:#f5f5f5;background:#212121}
.page-explorer::backdrop{background:#0009}
.page-explorer header,.page-explorer footer{display:flex;justify-content:space-between;align-items:center;gap:.5rem;padding:0}
.page-explorer header{position:sticky;top:0;height:auto;background:inherit;padding-bottom:.5rem}
.shortcut-list{display:grid;grid-template-columns:minmax(0,max-content) 1fr;gap:.6rem 1rem;margin-bottom:0}
.shortcut-list dd{margin:0}
.reader-stage img{vertical-align:top}
.page-error{position:absolute;top:50%;left:50%;transform:translate(-50%,-50%);text-align:center}
.scale-screen img{width:100%;height:100%;object-fit:contain}
.scale-width img{width:100%;height:auto}
.scale-original img{max-width:none}
.spread{display:flex;justify-content:center;min-height:100%}
.spread-slot{min-width:0;width:100%}
.two-slots .spread-slot{width:50%}
.scale-screen .spread{height:100%}
.scale-screen .two-slots .spread-slot:first-child :deep(img){object-position:right center}
.scale-screen .two-slots .spread-slot:last-child :deep(img){object-position:left center}
.scale-screen .two-slots[dir=rtl] .spread-slot:first-child :deep(img){object-position:left center}
.scale-screen .two-slots[dir=rtl] .spread-slot:last-child :deep(img){object-position:right center}
.scale-screen .spread :deep(img){width:100%;height:100%;object-fit:contain}
.scale-width .spread :deep(img){width:100%;height:auto}
.scale-original .spread{width:max-content;min-width:100%}
.scale-original .two-slots .spread-slot{width:auto;min-width:0;flex:1}
.scale-original .two-slots .spread-slot:first-child{text-align:end}
.scale-original .two-slots .spread-slot:last-child{text-align:start}
.reader-top,.reader-bottom,.reader-options,.reader-message{position:absolute;background:var(--bg-surface)}
.reader-top{inset:0 0 auto;gap:8px}
.reader-top .actions {gap:4px}
.reader-top .actions > button {padding:0;width:40px;height:40px;background:transparent;border-color:transparent}
.reader-top .actions > button:is(:hover,[aria-expanded=true]) {color:var(--accent);background:var(--accent-soft)}
.reader-bottom {justify-content:center;padding:8px;border-top:1px solid var(--border-subtle)}
.reader-bottom input {accent-color:var(--accent)}
.reader-top > a {min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.reader-top > span,.reader-top .actions {flex-shrink:0}
.reader-bottom{inset:auto 0 0;gap:4px;padding-bottom:max(8px,env(safe-area-inset-bottom))}
.reader-bottom :is(button,a){display:grid;place-items:center;min-width:40px;height:40px;padding:0;background:transparent;border-color:transparent;color:inherit}
.reader-bottom :is(button,a):hover{color:var(--accent);background:var(--accent-soft)}
.reader-bottom input[type=range]{flex:1;min-width:40px;max-width:720px;margin:0 6px;padding:0;cursor:pointer}
.reader-bottom .page-number,.reader-bottom .jump-page{font-variant-numeric:tabular-nums;min-width:72px;white-space:nowrap;padding:0 4px}
.reader-bottom .jump-page{width:76px;height:40px;text-align:center}
.reader-options{right:12px;top:calc(100% + 4px);padding:18px;display:grid;gap:14px;border:1px solid #515151}
.reader-options{
  max-height:calc(100dvh - 100% - 8px);
  box-sizing:border-box;
  overflow-y:auto;
  overscroll-behavior:contain;
  z-index:1;
}
.reader-options{width:min(420px,calc(100vw - 24px));border:1px solid var(--border-subtle);border-radius:8px;box-shadow:0 14px 44px #0008;gap:12px}
.options-title{display:flex;justify-content:space-between;align-items:center;font-size:18px}
.options-title button{background:transparent;padding:6px;border:none}
.reader-options>strong{color:var(--accent);font-size:14px;border-top:1px solid var(--border-subtle);padding-top:12px}
.reader-options select{width:60%;min-width:0}
.reader-options input[type=checkbox]{appearance:none;width:40px;height:24px;padding:3px;border:0;border-radius:18px;background:#505664;cursor:pointer}
.reader-options input[type=checkbox]:before{display:block;content:"";background:white;width:18px;height:18px;border-radius:50%}
.reader-options input:checked{background:var(--accent)}
.reader-options input:checked:before{transform:translateX(16px)}
.scale-height .spread{height:100%;width:max-content;min-width:100%}
.scale-height .spread-slot :deep(img),.scale-height :deep(.comic-frame img),.scale-height :deep(> img){height:100%;width:auto;max-width:none}
@media(prefers-reduced-motion:no-preference){
.animate-turn :deep(.comic-frame img),.animate-turn .spread,.animate-turn>img{animation:turn 145ms ease-out}
@keyframes turn{from{opacity:.7;transform:translateY(5px)}}
}
.reader-options label{display:flex;align-items:center;justify-content:space-between;gap:18px}
.reader-message{left:10px;max-width:calc(100% - 20px);overflow-wrap:anywhere;bottom:max(8px,var(--footer-inset));margin:0;padding:8px}
.boundary-prompt{pointer-events:none}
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
