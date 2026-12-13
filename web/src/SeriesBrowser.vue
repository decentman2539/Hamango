<script setup lang="ts">
import ReadBadge from './ReadBadge.vue'
import ShelfSort from './ShelfSort.vue'
import { Layers, Search} from '@lucide/vue'
import ShelfMode from './ShelfMode.vue'
import ShelfScan from './ShelfScan.vue'
import EmptyShelfStatus from './EmptyShelfStatus.vue'
import ShelfFilters from './ShelfFilters.vue'
import {appendShelfFilters, shelfFilters} from './shelfFilters'
import CatalogPagination from './CatalogPagination.vue'
import {routePage} from './pagination'
import {computed,nextTick,ref,watch} from 'vue'
import {useRoute,useRouter} from 'vue-router'
import {completedScan,coverURL,seriesCoverURL,libraries,seriesPath} from './library'
import {rememberKeyboardLink, restoreKeyboardLink, restoreShelfScroll} from './shelfScroll'
import {vNearbyCover} from './nearbyCover'
import {user} from './session'
import {loadSeriesPage,ShelfFilterError,type SeriesCard} from './shelfPages'
const route=useRoute(), router=useRouter()
const items=ref<SeriesCard[]>([]), total=ref(0), loading=ref(true), error=ref<Error>(), retry=ref(0)
const library=computed(()=>String(route.params.library || ''))
const shelf=computed(()=>library.value ? '/library/'+library.value+'/volumes' : '/library')
const counts=ref('')
const page=computed(()=>routePage(route.query.page))
const query=computed(()=>String(route.query.q || ''))

const randomSort = computed(() => typeof route.query.sort === 'string' && /^random-[0-9a-f]{8}$/i.test(route.query.sort))
const sort = computed(() => typeof route.query.sort==='string' ? route.query.sort : '')
const term=ref('')
function changeSort(value:string) {
  if (value === 'random') reshuffle()
  else router.push({query: {...route.query, sort: value || undefined, page: undefined}})
}
function reshuffle() {
  const [seed] = crypto.getRandomValues(new Uint32Array(1))
  router.push({query: {...route.query, sort: 'random-' + seed.toString(16).padStart(8, '0'), page: undefined}})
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
watch([query, page, library], ([value]) => {
  term.value = value
}, {immediate: true})
function search(){router.push({query:{...route.query,page:undefined,volumePage:undefined,q:term.value.trim() || undefined}})}
const requestQuery = computed(() => {
  const params = new URLSearchParams(filterParams.value)
  params.set('library', library.value)
  if(library.value) params.set('mixed','true')
  params.set('page', String(page.value))
  params.set('q', query.value)
  if (sort.value) params.set('sort', sort.value)
  return params.toString()
})
const userId = computed(() => user.value?.id)
const displayedPage = ref<{query: string; userId: number}>()
const keepVisibleDuringRefresh = computed(() => items.value.length > 0 &&
  displayedPage.value?.query === requestQuery.value && displayedPage.value.userId === userId.value)

watch([requestQuery,userId,retry,completedScan],async ([params,owner],_,cleanup)=>{
  const controller=new AbortController()
  cleanup(()=>controller.abort())
  const requestedPage = page.value
  loading.value=true
  error.value=undefined
  try {
    if (owner === undefined) return
    const data=await loadSeriesPage(owner,params,controller.signal)
    if(controller.signal.aborted)return
    items.value=data.items
    displayedPage.value = {query: params, userId: owner}
    total.value=data.total
    counts.value = [data.seriesTotal ?? data.total, data.bookTotal].map((n,i) =>
      n ? (i ? '散本 ' + n + ' 本' : n + ' 个系列') : '').filter(Boolean).join(' · ')
    const last=Math.max(1,Math.ceil(data.total/24))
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
const sortSelect = ref<InstanceType<typeof ShelfSort>>()
function retrySeries(event: MouseEvent) {
  if (event.detail === 0) sortSelect.value?.focus()
  retry.value++
}
const seriesGrid = ref<HTMLElement>()
function restoreWhenReady() {
  if (!filtersReady.value || loading.value || error.value) return
  restoreShelfScroll(route.fullPath)
  restoreKeyboardLink(seriesGrid.value)
}
watch(filtersReady, restoreWhenReady, {flush: 'post'})
</script>
<template>
<div class="wrap">
  <ShelfFilters v-model:ready="filtersReady" :revision="completedScan">
    <template #heading>
      <h1>{{libraries.find(l=>l.publicId===library)?.name || (library ? '书库不可用' : '全部书库')}}</h1>
      <span v-if="!error && (!loading || keepVisibleDuringRefresh)" class="shelf-count">{{counts}}</span>
    </template>
    <template #before>
      <ShelfMode :to="{path:shelf, query:{...filters,q:query || undefined,filters:route.query.filters,tagSearch:route.query.tagSearch,sort:route.query.volumeSort,seriesSort:sort || undefined,seriesInitial:initial || undefined,page:route.query.volumePage,seriesPage:route.query.page}}"/>
      <ShelfSort ref="sortSelect" series :model-value="randomSort ? 'random' : sort" @update:model-value="changeSort"/>
      <button v-if="randomSort" @click="reshuffle">重新打乱</button>
    </template>
    <template #after><ShelfScan/></template>
    <template #extra>
      <form class="library-search" @submit.prevent="search">
        <input type="search" aria-label="系列或卷册" placeholder="搜索系列或卷册" v-model="term">
        <button aria-label="搜索系列" title="搜索系列"><Search :size="17"/></button>
        <label>首字母 <select v-model="initial">
          <option v-if="initial && initial !== '#' && !initials.includes(initial)" :value="initial" disabled>无效首字母</option>
          <option value="">全部</option>
          <option v-for="letter in initials" :key="letter">{{letter}}</option>
          <option>#</option>
        </select></label>
      </form>
    </template>
  </ShelfFilters>
  <div v-if="query || initial" class="active-filters">
    <button class="chip" v-if="query" @click="term=''; search()">{{query}} ×</button>
    <button class="chip" v-if="initial" @click="initial=''">首字母 {{initial}} ×</button>
  </div>
  <p v-if="error" role="alert">{{error.message}} <button v-if="!(error instanceof ShelfFilterError)" @click="retrySeries">重试</button></p>
  <p v-else-if="loading && !keepVisibleDuringRefresh">正在加载书架…</p>
  <template v-else>
    <EmptyShelfStatus v-if="!total" :active="!!user?.admin && !library && !query && !filterParams && page === 1" fallback="没有找到系列"/>
    <CatalogPagination top :page="page" :pages="Math.ceil(total/24)" label="系列分页"/>
    <div ref="seriesGrid" class="grid" :class="{'shelf-ready': filtersReady && !loading}"><RouterLink class="card" v-for="s in items" :key="s.bookId || seriesPath(s)" @click.capture="rememberKeyboardLink" :to="s.bookId ? {path:'/book/'+s.bookId,query:{list:route.query.readList,shelf:route.fullPath}} : {path:seriesPath(s), query:{...filters,q:query || undefined,filters:route.query.filters,tagSearch:route.query.tagSearch}}">
      <div class="card-cover"><img v-nearby-cover="s.bookId ? coverURL({id:s.bookId,modified:s.modified}) : seriesCoverURL(s.libraryId,s.series)" alt=""><ReadBadge v-if="s.completed"/></div>
      <strong class="card-title" :title="s.title || s.series">{{s.title || s.series}}</strong>
      <small><template v-if="s.bookId">{{s.pages}} 页</template><template v-else><Layers :size="14" aria-hidden="true"/> {{s.volumes}} 卷</template> <template v-if="!library">· {{libraries.find(l=>l.id===s.libraryId)?.name}}</template></small>
    </RouterLink></div>
    <CatalogPagination :page="page" :pages="Math.ceil(total/24)" label="系列分页"/>
  </template>
</div>
</template>

<style scoped>
.library-search {grid-column:1/-1; display:flex; flex-wrap:wrap; align-items:center; gap:8px}
.library-search input {flex:1; min-width:140px; max-width:420px}
small {display:flex;align-items:center;gap:5px}
</style>
