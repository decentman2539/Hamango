<script setup lang="ts">
import EmptyShelfStatus from './EmptyShelfStatus.vue'
import ShelfFilters from './ShelfFilters.vue'
import {appendShelfFilters, shelfFilters} from './shelfFilters'
import CatalogPagination from './CatalogPagination.vue'
import {routePage} from './pagination'
import {computed,nextTick,ref,watch} from 'vue'
import {useRoute,useRouter} from 'vue-router'
import {completedScan,seriesCoverURL,libraries,seriesPath} from './library'
import {rememberKeyboardLink, restoreKeyboardLink, restoreShelfScroll} from './shelfScroll'
import {vNearbyCover} from './nearbyCover'
import {user} from './session'
import {loadSeriesPage,ShelfFilterError,type SeriesCard} from './shelfPages'
const route=useRoute(), router=useRouter()
const items=ref<SeriesCard[]>([]), total=ref(0), loading=ref(true), error=ref<Error>(), retry=ref(0)
const library=computed(()=>String(route.params.library || ''))
const shelf=computed(()=>library.value ? '/library/'+library.value : '/library')
const page=computed(()=>routePage(route.query.page))
const query=computed(()=>String(route.query.q || ''))
const sortOptions = [
  {value: '', label: '按书库'},
  {value: 'name-asc', label: '系列名升序'},
  {value: 'name-desc', label: '系列名降序'},
  {value: 'read-desc', label: '最近阅读优先'},
  {value: 'read-asc', label: '最早阅读优先'},
  {value: 'release-desc', label: '最近发行优先'},
  {value: 'release-asc', label: '最早发行优先'},
  {value: 'added-desc', label: '最近入库优先'},
  {value: 'added-asc', label: '最早入库优先'},
  {value: 'updated-desc', label: '最近更新优先'},
  {value: 'updated-asc', label: '最早更新优先'},
  {value: 'volumes-desc', label: '卷数从多到少'},
  {value: 'volumes-asc', label: '卷数从少到多'},
  {value: 'random', label: '随机排序'}
]
const randomSort = computed(() => typeof route.query.sort === 'string' && /^random-[0-9a-f]{8}$/i.test(route.query.sort))
const sort = computed(() => randomSort.value ? String(route.query.sort) :
  sortOptions.find(option => option.value !== 'random' && option.value === route.query.sort)?.value ?? '')
const term=ref('')
function changeSort(event: Event) {
  const value = (event.target as HTMLSelectElement).value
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
const sortSelect = ref<HTMLSelectElement>()
function retrySeries(event: MouseEvent) {
  if (event.detail === 0) sortSelect.value?.focus({preventScroll: true})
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
    <template #heading><h1>{{libraries.find(l=>String(l.id)===library)?.name || '全部书库'}} · 系列</h1></template>
    <template #before><RouterLink :to="{path:shelf, query:{...filters,q:query || undefined,filters:route.query.filters,tagSearch:route.query.tagSearch,sort:route.query.volumeSort,seriesSort:sort || undefined,seriesInitial:initial || undefined,page:route.query.volumePage,seriesPage:route.query.page}}">按卷册浏览</RouterLink></template>
  </ShelfFilters>
  <form class="actions" style="margin: 12px 0;" @submit.prevent="search"><label>系列或卷册 <input type="search" v-model="term"></label> <button>搜索系列</button></form>
  <div class="actions" style="margin: 12px 0;">
  <label>系列排序
    <select ref="sortSelect" :value="randomSort ? 'random' : sort" @change="changeSort">
      <option v-for="option in sortOptions" :key="option.value" :value="option.value">{{option.label}}</option>
    </select>
  </label>
  <label>首字母
    <select v-model="initial">
      <option v-if="initial && initial !== '#' && !initials.includes(initial)" :value="initial" disabled>无效首字母</option>
      <option value="">全部</option>
      <option v-for="letter in initials" :key="letter">{{letter}}</option>
      <option>#</option>
    </select>
  </label>
  <button v-if="randomSort" @click="reshuffle">重新打乱</button>
  </div>
  <p v-if="error" role="alert">{{error.message}} <button v-if="!(error instanceof ShelfFilterError)" @click="retrySeries">重试</button></p>
  <p v-else-if="loading && !keepVisibleDuringRefresh">正在加载系列…</p>
  <template v-else>
    <p v-if="total">{{total}} 个系列</p>
    <EmptyShelfStatus v-else :active="!!user?.admin && !library && !query && !filterParams && page === 1" fallback="没有找到系列"/>
    <div ref="seriesGrid" class="grid" :class="{'shelf-ready': filtersReady && !loading}"><RouterLink class="card" v-for="s in items" :key="seriesPath(s)" @click.capture="rememberKeyboardLink" :to="{path:seriesPath(s), query:{...filters,q:query || undefined,filters:route.query.filters,tagSearch:route.query.tagSearch}}">
      <img v-nearby-cover="seriesCoverURL(s.libraryId,s.series)" alt=""><strong class="card-title" :title="s.series">{{s.series}}</strong>
      <small>{{s.volumes}} 卷 <template v-if="!library">· {{libraries.find(l=>l.id===s.libraryId)?.name}}</template></small>
    </RouterLink></div>
    <CatalogPagination :page="page" :pages="Math.ceil(total/24)" label="系列分页"/>
  </template>
</div>
</template>

<style scoped>
.row h1 {
  min-width: 0;
  overflow-wrap: anywhere;
}
.row > a {
  flex-shrink: 0;
}
</style>
