<script setup lang="ts">
import LoadingIndicator from './LoadingIndicator.vue'
import ViewportPager from './ViewportPager.vue'
import {vImagePlaceholder, vNearbyCover} from "./nearbyCover"
import GridCapacity from './GridCapacity.vue'
import CatalogPagination from './CatalogPagination.vue'
import {routePage, samePageSet} from './pagination'
import {user} from "./session"
import ReadBadge from './ReadBadge.vue'
import SortNote from './SortNote.vue'
import ShelfSort from './ShelfSort.vue'
import { Pencil} from '@lucide/vue'
import ShelfMode from './ShelfMode.vue'
import ShelfScan from './ShelfScan.vue'
import SeriesMetadata from "./SeriesMetadata.vue"
import SelectionActions from './SelectionActions.vue'
import RemoveBooks from './RemoveBooks.vue'
import SeriesFavorite from './SeriesFavorite.vue'
import SeriesReading from "./SeriesReading.vue"
import {computed,nextTick,ref,watch} from 'vue'
import {useRoute,useRouter} from 'vue-router'
import {useShelfRevision,completedScan,libraries,cardSeries,seriesVolumeTitle,cardSubtitles,coverURL,seriesCoverURL,refreshSeriesCover} from './library'
import {loadShelfPage,ShelfFilterError,type ShelfCard} from './shelfPages'
import ShelfScanStatus from './ShelfScanStatus.vue'
import ShelfFilters from './ShelfFilters.vue'
import {appendShelfFilters, shelfFilters} from './shelfFilters'
import {rememberKeyboardLink, restoreKeyboardLink, restoreShelfScroll} from './shelfScroll'
import {ensureShelfPreferences,saveShelfPreference,shelfPreferences} from './shelfPreferences'
const route=useRoute()
const router=useRouter()
const current=computed(()=>libraries.value.find(lib=>lib.id===route.params.library))
const series=computed(()=>String(route.params.series || ''))
const library=computed(()=>String(route.params.library || ''))
const seriesMetadata=ref<InstanceType<typeof SeriesMetadata>>()
const seriesView=computed(()=>({
 path:library.value ? '/library/'+library.value : '/browse-series',
 query:{
  q:route.query.q,...shelfFilters(route.query),filters:route.query.filters,tagSearch:route.query.tagSearch,
  sort:route.query.seriesSort,initial:route.query.seriesInitial,volumeSort:route.query.sort,
  page:route.query.seriesPage,volumePage:route.query.page
 }
}))
watch(() => user.value?.id, owner => { void ensureShelfPreferences(owner) }, {immediate:true})
const sort=computed({
 get:()=>String(route.query.sort || shelfPreferences.value.volumeSort || 'series'),
 set:(value:string)=>{
  void saveShelfPreference('volumeSort', value || 'series')
  return router.push({query:{...route.query,sort:value==='series'?undefined:value,page:undefined}})
 }
})
const pageSize = ref(0)
const page=computed(() => routePage(route.query.page))

const results=ref<ShelfCard[]>([]), total=ref(0)
const subtitles=computed(() => cardSubtitles(results.value, b => series.value ? undefined : cardSeries(b)))
const loading=ref(true), error=ref<Error>(), retry=ref(0)
const nextPage=ref(0), loadingMore=ref(false), moreError=ref(false)
let moreController:AbortController|undefined
const displayedPage = ref<{query:string; userId:number}>()
const pages=computed(()=>Math.max(1,Math.ceil(total.value/pageSize.value)))
const scope=computed(()=>{
 const query=new URLSearchParams()
 if(route.params.library)query.set('library',String(route.params.library))
 return query.toString()
})
const query=computed(()=>{
 const params=new URLSearchParams(scope.value)
 params.set('page',String(page.value))
 params.set('pageSize',String(pageSize.value))
 appendShelfFilters(params, route.query)
 if(sort.value!=='series')params.set('sort',sort.value)
 if(route.params.series)params.set('series',String(route.params.series))
 if(route.query.q)params.set('q',String(route.query.q))
 return params.toString()
})
const selectedBooks = ref<string[]>([])
const savingSelection = ref(false)
const seriesReading = ref<InstanceType<typeof SeriesReading>>()
function afterRemoval(count:number) {
  if (series.value) {
    // The shelf count may only include filtered volumes.
    if (seriesReading.value?.total === count) return router.replace(seriesView.value.path)
    refreshSeriesCover()
  }
  completedScan.value++
}
function afterVolumeProgressChange() {
  retry.value++
  seriesReading.value?.refresh()
}
function afterSeriesProgressChange() {
  selectedBooks.value = []
  retry.value++
}
watch(query, () => {
  selectedBooks.value = []
  savingSelection.value = false
})
const scanRevision = useShelfRevision(savingSelection)
watch([query,retry,scanRevision],async ([params],_,onCleanup)=>{
 if (!pageSize.value) return
 const controller=new AbortController()
 moreController?.abort()
 moreController=undefined
 loadingMore.value=false
 moreError.value=false
 onCleanup(()=>{
  controller.abort()
  moreController?.abort()
  moreController=undefined
  loadingMore.value=false
 })
 loading.value=true
 error.value=undefined
 try{
  if (!user.value) throw Error()
  const data=await loadShelfPage(user.value.id, params, controller.signal)
  if(controller.signal.aborted)return
  results.value=data.items
  displayedPage.value = {query: params, userId: user.value.id}
  const visible = new Set(data.items.map(book => book.id))
  selectedBooks.value = selectedBooks.value.filter(id => visible.has(id))
  total.value=data.total
  nextPage.value=page.value+1
  if(page.value>pages.value)await router.replace({query:{...route.query,page:String(pages.value)}})
 }catch(cause){
  if(!controller.signal.aborted)error.value=cause instanceof ShelfFilterError ? cause : new Error('无法加载书架')
 }
 finally{
  if(!controller.signal.aborted){
   loading.value=false
   await nextTick()
   if(!controller.signal.aborted)restoreWhenReady()
  }
 }
},{immediate:true})
async function loadMore() {
 const owner=user.value?.id
 const pageToLoad=nextPage.value
 if (!owner || loadingMore.value || moreError.value || !results.value.length || results.value.length>=total.value || !pageToLoad) return
 const request=new URLSearchParams(query.value)
 request.set('page',String(pageToLoad))
 const controller=new AbortController()
 moreController=controller
 loadingMore.value=true
 try {
  const data=await loadShelfPage(owner,request.toString(),controller.signal)
  if(controller.signal.aborted || moreController!==controller) return
  const seen=new Set(results.value.map(book=>book.id))
  results.value=[...results.value,...data.items.filter(book=>!seen.has(book.id))]
  total.value=data.total
  nextPage.value=pageToLoad+1
 } catch {
  if (!controller.signal.aborted && moreController===controller) moreError.value=true
 } finally {
  if(moreController===controller){moreController=undefined;loadingMore.value=false}
 }
}
function retryMore() {
 moreError.value=false
 void loadMore()
}
const filtered = computed(() => !!series.value || !!route.query.q || Object.values(shelfFilters(route.query)).some(Boolean) || page.value !== 1)
const filtersReady = ref(true)
const layoutReady=computed(()=>!loading.value && !error.value && filtersReady.value)
const keepVisibleDuringRefresh = computed(() => results.value.length > 0 &&
  displayedPage.value?.query === query.value && displayedPage.value.userId === user.value?.id)
const showHeading = computed(() => !error.value && (!loading.value ||
  (displayedPage.value?.userId === user.value?.id && samePageSet(displayedPage.value?.query, query.value))))
const sortSelect = ref<InstanceType<typeof ShelfSort>>()
function retryShelf(event: MouseEvent) {
 if (event.detail === 0) sortSelect.value?.focus()
 retry.value++
}
const shelfGrid = ref<HTMLElement>()
function restoreWhenReady() {
 if (layoutReady.value || error.value) restoreShelfScroll(route.fullPath)
 if (layoutReady.value) restoreKeyboardLink(shelfGrid.value)
}
watch(filtersReady, () => restoreWhenReady(), {flush: 'post'})
</script>
<template>
<div class="wrap">
<ShelfFilters v-model:ready="filtersReady" :revision="scanRevision">
  <template v-if="series" #cover>
    <img v-image-placeholder class="series-cover" :src="seriesCoverURL(library, series)" alt="系列封面">
  </template>
  <template #heading>
    <h1 :title="series || current?.name">{{series || current?.name || (library ? '书库不可用' : route.query.q ? '搜索结果' : '全部书库')}}</h1>
    <span v-if="showHeading" class="shelf-count">{{total}} 本书</span>
  </template>
  <template #pagination>
    <CatalogPagination v-if="showHeading" :page="page" :pages="pages" label="书架分页"/>
  </template>
  <template #before>
    <SeriesFavorite v-if="series && library" :target="{folder:{libraryId:library,series}}"/>
    <button v-if="series && user?.admin" class="edit-series" :disabled="!seriesMetadata?.ready"
      aria-label="编辑系列资料" title="编辑系列资料" @click="seriesMetadata?.edit()"><Pencil :size="17" aria-hidden="true"/></button>
    <RemoveBooks v-if="series && library && user?.admin" :disabled="!total || !!selectedBooks.length || loading" :key="route.path" label="删除系列"
      :series="[{libraryId:library,series}]" @removed="router.replace(seriesView.path)"/>
    <ShelfMode v-if="!series" :to="seriesView" volumes/>
    <ShelfSort ref="sortSelect" v-model="sort"/>
  </template>
  <template v-if="series" #summary>
    <SeriesReading v-if="series" :key="JSON.stringify([route.path, scanRevision])" ref="seriesReading"
      :library="library" :series="series" @changed="afterSeriesProgressChange"/>
    <SeriesMetadata ref="seriesMetadata" :key="route.path" :library="library" :series="series" :revision="scanRevision"/>
  </template>
  <template #after><ShelfScan/></template>
</ShelfFilters>
<GridCapacity v-model="pageSize" :page="page" :ready="layoutReady" :paused="!!selectedBooks.length || savingSelection" :sort="sort"/>
<SelectionActions :key="query" v-model="selectedBooks" v-model:saving="savingSelection" :books="results" @changed="afterVolumeProgressChange" @removed="afterRemoval"/>
<ShelfScanStatus :library="series ? '' : library" :empty="!loading && !error && !total" :filtered="filtered" fallback="没有找到书籍"/>
<p v-if="error" role="alert">{{error.message}} <button v-if="!(error instanceof ShelfFilterError)" @click="retryShelf">重试</button></p>
<LoadingIndicator v-else-if="loading && !keepVisibleDuringRefresh" label="正在加载书架"/>
<template v-else>
<div ref="shelfGrid" class="grid" :class="{'shelf-ready':layoutReady}"><div class="volume-card selectable-card" v-for="b in results" :key="b.id">
<label class="cover-select"><input type="checkbox" v-model="selectedBooks" :value="b.id" :aria-label="'选择 '+b.title" :disabled="savingSelection"></label>
<RouterLink class="card" @click.capture="rememberKeyboardLink" :to="{path:'/book/'+b.id, query:{list:route.query.readList, shelf:route.fullPath}}"><div class="card-cover"><img v-nearby-cover="coverURL(b)" alt=""><ReadBadge v-if="b.completed"/></div><strong class="card-title" :title="b.title">{{series ? seriesVolumeTitle(b) : b.title}}</strong><small class="card-meta"><span v-if="subtitles.get(b)" class="series-name" :title="subtitles.get(b)">{{subtitles.get(b)}}</span><span>{{subtitles.get(b) ? '· ' : ''}}{{b.pages}} 页</span></small><SortNote :sort="sort" :item="b"/></RouterLink></div></div>
<ViewportPager v-if="results.length < total" :has-more="results.length < total" :loading="loadingMore" :generation="results.length" @load="loadMore"/>
<LoadingIndicator v-if="loadingMore" inline label="正在加载更多"/>
<p v-if="moreError" class="pager-error" role="alert">无法加载更多书籍 <button @click="retryMore">重试</button></p>
</template></div></template>

<style scoped>
.series-cover { display:block; width:100px; aspect-ratio:2/3; object-fit:cover; border-radius:var(--radius-sm); box-shadow:var(--shadow-sm); }
.wrap :deep(.shelf-tools .remove-books) {height:40px}
.edit-series { padding:8px; color:var(--text-secondary); flex:none; }
.card-meta { display:flex; align-items:baseline; gap:4px; min-width:0; }
.series-name { overflow:hidden; text-overflow:ellipsis; white-space:nowrap; }
.card-meta > :last-child { flex:none; }
@media (max-width:600px) {
  .series-cover { width:clamp(72px,22vw,96px); }
}
</style>
