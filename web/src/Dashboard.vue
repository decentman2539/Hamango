<script lang="ts">
import {historyPositions} from './shelfScroll'
const positions = historyPositions<Record<string, number>>()
</script>

<script setup lang="ts">
import LoadingIndicator from './LoadingIndicator.vue'
import ViewportPager from './ViewportPager.vue'
import GridCapacity from './GridCapacity.vue'
import CatalogPagination from './CatalogPagination.vue'
import ReadBadge from './ReadBadge.vue'
import {vNearbyCover} from './nearbyCover'
import {routePage} from './pagination'
import {computed,nextTick,watch,ref} from 'vue'
import {completedScan,cardSeries,seriesCoverURL,coverURL,seriesPath,type Book} from './library'

import {rememberKeyboardLink, restoreKeyboardLink, restoreShelfScroll} from './shelfScroll'
import {waitForLibraryWrites} from './bookEdits'
import {user} from './session'
import ResumeCard from './ResumeCard.vue'
import {onBeforeRouteLeave, onBeforeRouteUpdate, useRoute, useRouter} from 'vue-router'
const route=useRoute()
const router=useRouter()
const props=defineProps<{historyOnly?:boolean}>()
type Card=Pick<Book,'id'|'title'|'series'|'pages'|'libraryId'|'modified'> & {completed?:boolean}
interface HistoryEntry {book:Card;page:number;readAt:number}
const history=ref<HistoryEntry[]>([]), ongoing=ref<HistoryEntry[]>([])
const newest=ref<Card[]>([]),series=ref<Card[]>([])
const error=ref(''), loading=ref(true), retry=ref(0), hasNext=ref(false)
const pageSize = ref(0)
const page=computed(()=>routePage(route.query.page, 10_000_000))
const historyPage = ref(0)
const nextHistoryPage = ref(0)
const loadingMoreHistory = ref(false)
const moreHistoryError = ref(false)
let historyMoreController: AbortController | undefined
// Only a completed history request tells us whether a later page exists.
const moreHistory = computed(() => {
  if (page.value === historyPage.value) return hasNext.value
  return page.value < historyPage.value ? true : null
})
const dashboard = ref<HTMLElement>()
const heading = ref<HTMLHeadingElement>()
let entry = ''
function rememberRows() {
  if (props.historyOnly || loading.value || error.value) return
  const offsets: Record<string, number> = {}
  dashboard.value?.querySelectorAll<HTMLElement>('[data-home-row]').forEach(row => {
    offsets[row.dataset.homeRow!] = row.scrollLeft
  })
  positions.save(entry, offsets)
}
onBeforeRouteLeave(rememberRows)
onBeforeRouteUpdate(rememberRows)
function refresh(event: MouseEvent) {
  if (event.detail === 0) heading.value?.focus({preventScroll: true})
  retry.value++
}
watch([()=>props.historyOnly,page,()=>user.value?.id,retry,completedScan,pageSize],async ([historyOnly,currentPage,owner],previous,cleanup)=>{
 if (historyOnly && !pageSize.value) return
 if (!historyOnly || previous[2] !== owner) historyPage.value = 0
 const nextEntry = positions.key(owner+':'+route.fullPath)
 const refreshing = entry === nextEntry && !loading.value && !error.value
 entry = nextEntry
 const controller=new AbortController()
 historyMoreController?.abort()
 historyMoreController=undefined
 loadingMoreHistory.value=false
 moreHistoryError.value=false
 cleanup(()=>{
  controller.abort()
  historyMoreController?.abort()
  historyMoreController=undefined
  loadingMoreHistory.value=false
 })
 error.value=''
 if (!refreshing) {
  loading.value=true
  history.value=[];ongoing.value=[];newest.value=[];series.value=[]
 }
 try{
  const url=historyOnly?'/api/me/history?page='+currentPage+'&pageSize='+pageSize.value:'/api/dashboard'
  await waitForLibraryWrites()
  if(controller.signal.aborted)return
  const response=await fetch(url,{signal:controller.signal})
  if(!response.ok)throw Error()
  const data=await response.json()
  if(controller.signal.aborted)return
  if (historyOnly) {
    if (currentPage > 1 && data.items.length === 0) {
      await router.replace({query: {...route.query, page: undefined}})
      return
    }
    history.value = data.items
    historyPage.value = currentPage
    nextHistoryPage.value = currentPage + 1
    hasNext.value = data.hasNext
  }
  else {history.value=data.recent;ongoing.value=data.continue;newest.value=data.books;series.value=data.series}
 }catch{if(!controller.signal.aborted)error.value=historyOnly?'无法读取阅读记录':'无法加载主页'}
 finally{
  if(!controller.signal.aborted){
   loading.value=false
   if(error.value) restoreShelfScroll(route.fullPath)
   else {
    await nextTick()
    if (controller.signal.aborted) return
    const offsets = !refreshing && positions.get(entry)
    if (offsets) {
      dashboard.value?.querySelectorAll<HTMLElement>('[data-home-row]').forEach(row => {
        row.scrollLeft = offsets[row.dataset.homeRow!] ?? 0
      })
    }
    restoreShelfScroll(route.fullPath)
    restoreKeyboardLink(dashboard.value)
   }
  }
 }
},{immediate:true})
async function loadMoreHistory() {
 if (!props.historyOnly || loadingMoreHistory.value || moreHistoryError.value || !hasNext.value || !historyPage.value || !pageSize.value) return
 const pageToLoad = nextHistoryPage.value
 if (!pageToLoad) return
 const controller = new AbortController()
 historyMoreController = controller
 loadingMoreHistory.value = true
 try {
  await waitForLibraryWrites()
  const response = await fetch('/api/me/history?page='+pageToLoad+'&pageSize='+pageSize.value,{signal:controller.signal})
  if (!response.ok) throw Error()
  const data = await response.json() as {items:HistoryEntry[]; hasNext:boolean}
  if (controller.signal.aborted || historyMoreController !== controller) return
  const seen = new Set(history.value.map(entry => entry.book.id))
  history.value = [...history.value, ...data.items.filter(entry => !seen.has(entry.book.id))]
  nextHistoryPage.value = pageToLoad + 1
  hasNext.value = data.hasNext
 } catch {
  if (!controller.signal.aborted && historyMoreController===controller) moreHistoryError.value=true
 } finally {
  if (historyMoreController === controller) {
   historyMoreController = undefined
   loadingMoreHistory.value = false
  }
 }
}
function retryMoreHistory() {
 moreHistoryError.value=false
 void loadMoreHistory()
}
const shortDate = new Intl.DateTimeFormat('zh-CN',{month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',hour12:false})
const sections=computed(()=>[
  {id:'continue-reading',name:'继续阅读',items:ongoing.value.map(e=>({book:e.book,title:e.book.title,link:'/book/'+e.book.id+'/read?from=home',progress:e.page,note:'第 '+e.page+' 页 / '+e.book.pages+' 页'}))},
  {id:'recent-books',name:'新增卷册',items:newest.value.map(b=>({book:b,title:b.title,link:'/book/'+b.id,note:cardSeries(b),completed:b.completed}))},
  {id:'recent-series',name:'新增系列',items:series.value.map(b=>({book:b,title:b.series,link:seriesPath(b),note:''}))},
  {id:'recently-read',name:'最近阅读',items:history.value.map(e=>({book:e.book,title:e.book.title,link:'/book/'+e.book.id,completed:e.page>=e.book.pages,note:e.page>=e.book.pages?'':e.page+' / '+e.book.pages+' 页'}))}
].filter(section => section.items.length > 0))
</script>
<template>
<div ref="dashboard" class="wrap" :class="{'shelf-ready':!loading && !error}">
  <span ref="heading" tabindex="-1" class="sr-only">{{props.historyOnly?'历史记录':'主页'}}</span>
  <p v-if="error" role="alert">{{error}} <button @click="refresh">重试</button></p>
  <template v-if="historyOnly">
    <div v-if="!error && historyPage && (page > 1 || moreHistory)" class="catalog-title">
      <h1>历史记录</h1>
      <CatalogPagination :page="page" :has-next="moreHistory" label="历史分页"/>
    </div>
    <GridCapacity v-model="pageSize" :page="page" :ready="!loading && !error" history/>
    <LoadingIndicator v-if="loading" label="正在加载阅读记录"/>
    <p v-else-if="!error && !history.length" class="empty-state">暂无阅读记录</p>
    <template v-else-if="!error">
    <div class="grid history-grid">
      <ResumeCard v-for="entry in history" :key="entry.book.id" :book="entry.book" :page="entry.page"
        :read="{path:'/book/'+entry.book.id+'/read', query:{from:'history', historyPage:page > 1 ? page : undefined}}">
        <small class="history-meta">
          <span>{{entry.page}}/{{entry.book.pages}} 页</span>
          <time v-if="entry.readAt" :datetime="new Date(entry.readAt).toISOString()" :title="new Date(entry.readAt).toLocaleString()">{{shortDate.format(entry.readAt)}}</time>
        </small>
      </ResumeCard>
    </div>
    <ViewportPager v-if="hasNext" :has-more="hasNext" :loading="loadingMoreHistory" :generation="history.length" @load="loadMoreHistory"/>
    <LoadingIndicator v-if="loadingMoreHistory" inline label="正在加载更多阅读记录"/>
    <p v-if="moreHistoryError" class="pager-error" role="alert">无法加载更多阅读记录 <button @click="retryMoreHistory">重试</button></p>
    </template>
  </template>
  <template v-else>
    <LoadingIndicator v-if="loading" label="正在加载书库"/>
    <p v-else-if="!error && !sections.length" class="empty-state">书库中还没有书籍</p>
    <section v-for="section in sections" :key="section.id" class="home-section">
    <h2>{{section.name}}</h2>
    <div class="carousel" :data-home-row="section.id"><template v-for="item in section.items" :key="item.link">
      <ResumeCard v-if="'progress' in item" :book="item.book" :page="Number(item.progress)" :read="item.link">
        <small>{{item.note}}</small>
      </ResumeCard>
      <RouterLink v-else :to="item.link" class="card" @click.capture="rememberKeyboardLink">
      <div class="card-cover">
        <img v-nearby-cover="item.link.startsWith('/library/') ? seriesCoverURL(item.book.libraryId,item.book.series) : coverURL(item.book)" alt="">
        <ReadBadge v-if="'completed' in item && item.completed"/>
      </div>
      <strong class="card-title" :title="item.title">{{item.title}}</strong><small v-if="item.note">{{item.note}}</small>
    </RouterLink></template></div>
  </section></template>
</div>
</template>

<style scoped>
.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip: rect(0, 0, 0, 0);
  white-space: nowrap;
  border: 0;
}
.home-section:first-of-type, .history-grid {
  margin-top: 0;
}
.history-meta { display:flex; align-items:baseline; justify-content:space-between; gap:4px; white-space:nowrap; font-variant-numeric:tabular-nums; }
.history-meta span { color:var(--accent-hover); }
.history-meta time { font-size:11px; color:var(--text-muted); }
.history-grid .card { container-type:inline-size; }
@container (max-width:145px) {
  .card .history-meta, .history-meta time { font-size:10px; }
}
@media (max-width: 600px) {
  .home-section {margin-block: 20px}
  .home-section h2 {margin-block: 0 10px}
  .carousel .card :deep(strong) {
    display: -webkit-box;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 2;
    overflow: hidden;
  }
  .carousel { gap: 12px; }
}
.card-cover {
  position: relative;
  overflow: hidden;
  border-radius: var(--radius-sm);
  background: var(--bg-input);
}
.card-cover img {display: block}
</style>
