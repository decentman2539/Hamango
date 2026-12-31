<script setup lang="ts">
import LoadingIndicator from './LoadingIndicator.vue'
import ViewportPager from './ViewportPager.vue'
import SelectionActions from './SelectionActions.vue'
import ReadBadge from './ReadBadge.vue'
import SortNote from './SortNote.vue'
import ShelfSort from './ShelfSort.vue'
import {Layers} from '@lucide/vue'
import ShelfMode from './ShelfMode.vue'
import ShelfScan from './ShelfScan.vue'
import ShelfScanStatus from './ShelfScanStatus.vue'
import ShelfFilters from './ShelfFilters.vue'
import {appendShelfFilters, shelfFilters} from './shelfFilters'
import GridCapacity from './GridCapacity.vue'
import CatalogPagination from './CatalogPagination.vue'
import {routePage, samePageSet} from './pagination'
import {computed,nextTick,ref,watch} from 'vue'
import {useRoute,useRouter} from 'vue-router'
import {useShelfRevision,completedScan,coverURL,seriesCoverURL,libraries,seriesPath} from './library'
import {rememberKeyboardLink, restoreKeyboardLink, restoreShelfScroll} from './shelfScroll'
import {vNearbyCover} from './nearbyCover'
import {user} from './session'
import {randomSeriesSort,loadSeriesPage,seriesCounts,ShelfFilterError,type SeriesCard} from './shelfPages'
import {ensureShelfPreferences,saveShelfPreference,shelfPreferences} from './shelfPreferences'
const route=useRoute(), router=useRouter()
const items=ref<SeriesCard[]>([]), total=ref(0), loading=ref(true), error=ref<Error>(), retry=ref(0)
const nextPage=ref(0), loadingMore=ref(false), moreError=ref(false)
let moreController:AbortController|undefined
const library=computed(()=>String(route.params.library || ''))
const title=computed(()=>libraries.value.find(l=>l.id===library.value)?.name || (library.value ? '书库不可用' : '全部书库'))
const shelf=computed(()=>library.value ? '/library/'+library.value+'/volumes' : '/library')
const counts=ref('')
const pageSize = ref(0)
const selected = ref<string[]>([])
const saving = ref(false)
const volumes = computed(()=>items.value.flatMap(s=>s.bookId ? [{id:s.bookId,title:s.title || s.series,pages:s.pages!}] : []))
const folders = computed(()=>items.value.filter(s=>!s.bookId))
function key(s:SeriesCard) {return s.bookId || seriesPath(s)}
const page=computed(()=>routePage(route.query.page))
const pages=computed(()=>Math.max(1,Math.ceil(total.value/pageSize.value)))
const query=computed(()=>String(route.query.q || ''))

watch(() => user.value?.id, owner => { void ensureShelfPreferences(owner) }, {immediate:true})

const randomSort = computed(() => typeof route.query.sort === 'string' && /^random-[0-9a-f]{8}$/i.test(route.query.sort))
const sort = computed(() => typeof route.query.sort==='string' ? route.query.sort : shelfPreferences.value.seriesSort)
function changeSort(value:string) {
  if (value === 'random') reshuffle()
  else {
    void saveShelfPreference('seriesSort', value || '')
    router.push({query: {...route.query, sort: value || undefined, page: undefined}})
  }
}
function reshuffle() {
  router.push({query: {...route.query, sort: randomSeriesSort(), page: undefined}})
}
const filtersReady = ref(true)
const filters = computed(() => shelfFilters(route.query))
const initials = [...'ABCDEFGHIJKLMNOPQRSTUVWXYZ']
const initial = computed({
  get: () => typeof route.query.initial === 'string' ? route.query.initial : '',
  set: value => router.push({query: {...route.query, initial: value || undefined, page: undefined}}),
})
const filterParams = computed(() => {
  const params = new URLSearchParams()
  appendShelfFilters(params, route.query)
  if (initial.value) params.set('initial', initial.value)
  return params.toString()
})
const requestQuery = computed(() => {
  const params = new URLSearchParams(filterParams.value)
  params.set('library', library.value)
  if(library.value) params.set('mixed','true')
  params.set('page', String(page.value))
  params.set('pageSize', String(pageSize.value))
  params.set('q', query.value)
  if (sort.value) params.set('sort', sort.value)
  return params.toString()
})
const userId = computed(() => user.value?.id)
const displayedPage = ref<{query: string; userId: number}>()
const keepVisibleDuringRefresh = computed(() => items.value.length > 0 &&
  displayedPage.value?.query === requestQuery.value && displayedPage.value.userId === userId.value)
const showHeading = computed(() => !error.value && (!loading.value ||
  (displayedPage.value?.userId === userId.value && samePageSet(displayedPage.value?.query, requestQuery.value))))

watch([requestQuery,userId],()=>{
  selected.value=[]
  saving.value=false
})
const scanRevision = useShelfRevision(saving)
watch([requestQuery,userId,retry,scanRevision],async ([params,owner],_,cleanup)=>{
  if (!pageSize.value) return
  const controller=new AbortController()
  moreController?.abort()
  moreController=undefined
  loadingMore.value=false
  moreError.value=false
  cleanup(()=>{
    controller.abort()
    moreController?.abort()
    moreController=undefined
    loadingMore.value=false
  })
  const requestedPage = page.value
  loading.value=true
  error.value=undefined
  try {
    if (owner === undefined) return
    const data=await loadSeriesPage(owner,params,controller.signal)
    if(controller.signal.aborted)return
    items.value=data.items
    const visible = new Set(data.items.map(key))
    selected.value = selected.value.filter(id=>visible.has(id))
    displayedPage.value = {query: params, userId: owner}
    total.value=data.total
    counts.value = seriesCounts(data)
    nextPage.value = requestedPage + 1
    const last=pages.value
    if(requestedPage>last)await router.replace({query:{...route.query,page:String(last)}})
  } catch (cause) {
    if (!controller.signal.aborted) error.value = cause instanceof ShelfFilterError ? cause : new Error('无法加载系列')
  }
  finally {
    if(!controller.signal.aborted){
      loading.value=false
      await nextTick()
      if (!controller.signal.aborted) restoreWhenReady()
    }
  }
},{immediate:true})
async function loadMore() {
  const owner=userId.value
  const pageToLoad=nextPage.value
  if (owner === undefined || loadingMore.value || moreError.value || !items.value.length || items.value.length >= total.value || !pageToLoad) return
  const request=new URLSearchParams(requestQuery.value)
  request.set('page',String(pageToLoad))
  const controller=new AbortController()
  moreController=controller
  loadingMore.value=true
  try {
    const data=await loadSeriesPage(owner,request.toString(),controller.signal)
    if(controller.signal.aborted || moreController!==controller) return
    const seen=new Set(items.value.map(key))
    items.value=[...items.value,...data.items.filter(item=>!seen.has(key(item)))]
    total.value=data.total
    counts.value=seriesCounts(data)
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
const sortSelect = ref<InstanceType<typeof ShelfSort>>()
function retrySeries(event: MouseEvent) {
  if (event.detail === 0) sortSelect.value?.focus()
  retry.value++
}
const seriesGrid = ref<HTMLElement>()
function restoreWhenReady() {
  if (loading.value || (!filtersReady.value && !error.value)) return
  restoreShelfScroll(route.fullPath)
  if (!error.value) restoreKeyboardLink(seriesGrid.value)
}
watch(filtersReady, restoreWhenReady, {flush: 'post'})
</script>
<template>
<div class="wrap">
  <ShelfFilters v-model:ready="filtersReady" :revision="scanRevision">
    <template #heading>
      <h1 :title="title">{{title}}</h1>
      <span v-if="showHeading" class="shelf-count">{{counts}}</span>
    </template>
    <template #pagination>
      <CatalogPagination v-if="showHeading" :page="page" :pages="pages" label="系列分页"/>
    </template>
    <template #before>
      <ShelfMode :to="{path:shelf, query:{...filters,q:query || undefined,filters:route.query.filters,tagSearch:route.query.tagSearch,sort:route.query.volumeSort,seriesSort:sort || undefined,seriesInitial:initial || undefined,page:route.query.volumePage,seriesPage:route.query.page}}"/>
      <ShelfSort ref="sortSelect" series :model-value="randomSort ? 'random' : sort" @update:model-value="changeSort"/>
      <button v-if="randomSort" @click="reshuffle">重新打乱</button>
    </template>
    <template #after><ShelfScan/></template>
    <template #extra>
      <label>首字母 <select v-model="initial">
        <option v-if="initial && initial !== '#' && !initials.includes(initial)" :value="initial" disabled>无效首字母</option>
        <option value="">全部</option>
        <option v-for="letter in initials" :key="letter">{{letter}}</option>
        <option>#</option>
      </select></label>
    </template>
  </ShelfFilters>
  <div v-if="initial" class="active-filters">
    <button class="chip" @click="initial=''">首字母 {{initial}} ×</button>
  </div>
  <GridCapacity v-model="pageSize" :page="page" :ready="!loading && filtersReady" :paused="!!selected.length || saving" :sort="sort"/>
  <SelectionActions :key="requestQuery" v-model="selected" v-model:saving="saving" :books="volumes" :series="folders" @changed="retry++" @removed="completedScan++"/>
  <ShelfScanStatus :library="library" :empty="!loading && !error && !total" :filtered="!!query || !!filterParams || page !== 1" fallback="没有找到系列"/>
  <p v-if="error" role="alert">{{error.message}} <button v-if="!(error instanceof ShelfFilterError)" @click="retrySeries">重试</button></p>
  <LoadingIndicator v-else-if="loading && !keepVisibleDuringRefresh" label="正在加载书架"/>
  <template v-else>
    <div ref="seriesGrid" class="grid" :class="{'shelf-ready': filtersReady && !loading}">
    <div class="selectable-card" v-for="s in items" :key="key(s)">
      <label class="cover-select"><input type="checkbox" v-model="selected" :value="key(s)"
        :aria-label="'选择 '+(s.title || s.series)" :disabled="saving"></label>
      <RouterLink class="card" @click.capture="rememberKeyboardLink" :to="s.bookId ? {path:'/book/'+s.bookId,query:{list:route.query.readList,shelf:route.fullPath}} : {path:seriesPath(s), query:{...filters,q:query || undefined,filters:route.query.filters,tagSearch:route.query.tagSearch}}">
      <div class="card-cover"><img v-nearby-cover="s.bookId ? coverURL({id:s.bookId,modified:s.modified}) : seriesCoverURL(s.libraryId,s.series)" alt=""><ReadBadge v-if="s.completed"/></div>
      <strong class="card-title" :title="s.title || s.series">{{s.title || s.series}}</strong>
      <small><template v-if="s.bookId">{{s.pages}} 页</template><template v-else><Layers :size="14" aria-hidden="true"/> {{s.volumes}} 卷</template> <template v-if="!library">· {{libraries.find(l=>l.id===s.libraryId)?.name}}</template></small>
      <SortNote :sort="sort" :item="s"/>
      </RouterLink>
    </div></div>
    <ViewportPager v-if="items.length < total" :has-more="items.length < total" :loading="loadingMore" :generation="items.length" @load="loadMore"/>
    <LoadingIndicator v-if="loadingMore" inline label="正在加载更多"/>
    <p v-if="moreError" class="pager-error" role="alert">无法加载更多系列 <button @click="retryMore">重试</button></p>
  </template>
</div>
</template>

<style scoped>
small {display:flex;align-items:center;gap:5px}
</style>
