<script setup lang="ts">
import {vNearbyCover} from "./nearbyCover"
import CatalogPagination from './CatalogPagination.vue'
import {routePage} from './pagination'
import {useDownloadPermission,user} from "./session"
import SeriesVolumeImport from "./SeriesVolumeImport.vue"
import SeriesMetadata from "./SeriesMetadata.vue"
import VolumeActions from "./VolumeActions.vue"
import SeriesReading from "./SeriesReading.vue"
import {computed,nextTick,ref,watch} from 'vue'
import {useRoute,useRouter} from 'vue-router'
import {completedScan,libraries,cardSeries,cardSubtitles,coverURL,recentTasks,scan,scanning} from './library'
import {loadShelfPage,ShelfFilterError,type ShelfCard} from './shelfPages'
import ShelfFilters from './ShelfFilters.vue'
import {appendShelfFilters, shelfFilters} from './shelfFilters'
import {rememberKeyboardLink, restoreKeyboardLink, restoreShelfScroll} from './shelfScroll'
const route=useRoute()
const router=useRouter()
const current=computed(()=>libraries.value.find(lib=>lib.id===Number(route.params.library)))
useDownloadPermission()
const seriesFile = computed(() => '/api/series/file?' + new URLSearchParams({
 library: String(route.params.library),
 series: String(route.params.series),
}))
const sort=computed({
 get:()=>String(route.query.sort || 'series'),
 set:(value:string)=>router.push({query:{...route.query,sort:value==='series'?undefined:value,page:undefined}})
})
const page=computed(() => routePage(route.query.page))

const results=ref<ShelfCard[]>([]), total=ref(0)
const subtitles=computed(() => cardSubtitles(results.value, cardSeries))
const loading=ref(true), error=ref<Error>(), retry=ref(0)
const pages=computed(()=>Math.max(1,Math.ceil(total.value/24)))
const scope=computed(()=>{
 const query=new URLSearchParams()
 if(route.params.library)query.set('library',String(route.params.library))
 return query.toString()
})
const query=computed(()=>{
 const params=new URLSearchParams(scope.value)
 params.set('page',String(page.value))
 appendShelfFilters(params, route.query)
 if(sort.value!=='series')params.set('sort',sort.value)
 if(route.params.series)params.set('series',String(route.params.series))
 if(route.query.q)params.set('q',String(route.query.q))
 return params.toString()
})
const selectedBooks = ref<string[]>([])
const savingSelection = ref(false)
const seriesReading = ref<InstanceType<typeof SeriesReading>>()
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
const scanRevision = ref(completedScan.value)
watch([completedScan, savingSelection], ([revision, saving]) => {
  if (!saving) scanRevision.value = revision
})
watch([query,retry,scanRevision],async ([params],_,onCleanup)=>{
 const controller=new AbortController()
 onCleanup(()=>controller.abort())
 loading.value=true
 error.value=undefined
 try{
  if (!user.value) throw Error()
  const data=await loadShelfPage(user.value.id, params, controller.signal)
  if(controller.signal.aborted)return
  results.value=data.items
  const visible = new Set(data.items.map(book => book.id))
  selectedBooks.value = selectedBooks.value.filter(id => visible.has(id))
  total.value=data.total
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
const showScanStatus = computed(() => user.value?.admin && !loading.value && !error.value && total.value === 0 && query.value === 'page=1')
const emptyShelfScanning = ref(false)
watch([showScanStatus, user], async ([enabled], _, onCleanup) => {
  emptyShelfScanning.value = false
  if (!enabled) return
  const controller = new AbortController()
  let timer: ReturnType<typeof setTimeout> | undefined
  onCleanup(() => {
    controller.abort()
    clearTimeout(timer)
  })
  async function refresh() {
    const tasks = await recentTasks(false, controller.signal).catch(() => undefined)
    if (controller.signal.aborted) return
    emptyShelfScanning.value = tasks?.some(task => task.state === 'running') ?? false
    if (emptyShelfScanning.value) timer = setTimeout(refresh, 3000)
  }
  await refresh()
})
const filtersReady = ref(true)
const layoutReady=computed(()=>!loading.value && !error.value && filtersReady.value)
const sortSelect = ref<HTMLSelectElement>()
function retryShelf(event: MouseEvent) {
 if (event.detail === 0) sortSelect.value?.focus({preventScroll: true})
 retry.value++
}
const shelfGrid = ref<HTMLElement>()
function restoreWhenReady() {
 if (layoutReady.value) {
  restoreShelfScroll(route.fullPath)
  restoreKeyboardLink(shelfGrid.value)
 }
}
watch(filtersReady, () => restoreWhenReady(), {flush: 'post'})
</script>
<template><div class="wrap"><ShelfFilters v-model:ready="filtersReady" :revision="scanRevision"><template #heading><h1>{{route.params.series || (route.query.q ? '搜索结果' : current?.name || '全部书库')}}</h1></template><template #before><RouterLink v-if="!route.params.series" :to="{path:route.params.library?'/browse-series/'+route.params.library:'/browse-series',query:{q:route.query.q,...shelfFilters(route.query),filters:route.query.filters,tagSearch:route.query.tagSearch,sort:route.query.seriesSort,volumeSort:route.query.sort,page:route.query.seriesPage,volumePage:route.query.page}}">按系列浏览</RouterLink></template><template #after><button v-if="user?.admin" @click="scan(false, current?.id)" :disabled="scanning || (!!route.params.library && !current)">{{current ? '扫描当前书库' : '扫描全部书库'}}</button></template>
<template v-if="route.params.library && route.params.series" :key="JSON.stringify([route.path, scanRevision])">
  <SeriesReading ref="seriesReading" @changed="afterSeriesProgressChange" :library="String(route.params.library)" :series="String(route.params.series)"/>
  <SeriesMetadata :library="String(route.params.library)" :series="String(route.params.series)"/>
</template>
<template v-if="route.params.library && route.params.series">
  <SeriesVolumeImport v-if="user?.admin && current" :key="route.path" :library="current.id" :series="String(route.params.series)"/>
  <a v-if="user?.download && current" :href="seriesFile" download>下载系列</a>
</template>
</ShelfFilters>
<RouterLink v-if="route.query.q" class="chip search-filter" :to="{query: {...route.query, q: undefined, page: undefined, seriesPage: undefined}}"
  :aria-label="'清除搜索词 '+route.query.q">{{route.query.q}} ×</RouterLink>
<label class="shelf-sort">排序 <select ref="sortSelect" aria-label="排序" v-model="sort">
 <option value="series">默认系列顺序</option>
 <option value="title">书名升序</option>
 <option value="title-desc">书名降序</option>
 <option value="newest">最近入库优先</option>
 <option value="oldest">最早入库优先</option>
 <option value="updated-desc">最近更新优先</option>
 <option value="updated-asc">最早更新优先</option>
 <option value="read-desc">最近阅读优先</option>
 <option value="read-asc">最早阅读优先</option>
 <option value="release-desc">最近发行优先</option>
 <option value="release-asc">最早发行优先</option>
 <option value="pages-desc">页数从多到少</option>
 <option value="pages-asc">页数从少到多</option>
 <option value="file-name-asc">文件名升序</option>
 <option value="file-name-desc">文件名降序</option>
 <option value="file-size-desc">文件从大到小</option>
 <option value="file-size-asc">文件从小到大</option>
</select></label>
<VolumeActions select-all-label="全选本页" :key="query" v-model="selectedBooks" v-model:saving="savingSelection" :books="results" @changed="afterVolumeProgressChange"/>
<p v-if="error" role="alert">{{error.message}} <button v-if="!(error instanceof ShelfFilterError)" @click="retryShelf">重试</button></p>
<p v-else-if="loading">正在加载书架…</p>
<template v-else><p v-if="total">{{total}} 本书</p><div ref="shelfGrid" class="grid" :class="{'shelf-ready':layoutReady}"><div class="volume-card" v-for="b in results" :key="b.id">
<label class="cover-select"><input type="checkbox" v-model="selectedBooks" :value="b.id" :aria-label="'选择 '+b.title" :disabled="savingSelection"></label>
<RouterLink class="card" @click.capture="rememberKeyboardLink" :to="{path:'/book/'+b.id, query:{list:route.query.readList, shelf:route.fullPath}}"><img v-nearby-cover="coverURL(b)" alt=""><strong class="card-title" :title="b.title">{{b.title}}</strong><small class="card-meta"><span v-if="subtitles.get(b)" class="series-name" :title="subtitles.get(b)">{{subtitles.get(b)}}</span><span>{{subtitles.get(b) ? '· ' : ''}}{{b.pages}} 页</span></small></RouterLink></div></div>
<template v-if="!total">
  <p v-if="showScanStatus && emptyShelfScanning">正在扫描书库 · <RouterLink to="/tasks">查看扫描进度</RouterLink></p>
  <p v-else>没有找到书籍</p>
</template>
<CatalogPagination :page="page" :pages="pages" label="书架分页"/>
</template></div></template>

<style scoped>
.row { flex-wrap: wrap; }
.row h1 { overflow-wrap: anywhere; max-width: 100%; }
.search-filter { display: table; max-width: 100%; overflow-wrap: anywhere; }
.shelf-sort { display:inline-flex; align-items:center; gap:8px; margin-top:12px; }
.card-meta { display:flex; align-items:baseline; gap:4px; min-width:0; }
.series-name { overflow:hidden; text-overflow:ellipsis; white-space:nowrap; }
.card-meta > :last-child { flex:none; }
.volume-card { position:relative; min-width:0 }
@media (max-width: 600px) {
  .row { gap: 8px; }
  .row h1 { flex-basis: 100%; }
  .row > .actions { gap: 8px; }
  .shelf-filter { margin: 10px 0; padding: 8px; }
  .shelf-sort { margin-top: 6px; }
}
</style>
