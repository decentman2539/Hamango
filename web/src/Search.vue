<script lang="ts">
import {historyPositions, takeSearchEntry} from './shelfScroll'
interface SearchPosition {pages:number; left:number}
const positions = historyPositions<Record<string, SearchPosition>>()
</script>

<script setup lang="ts">
import LoadingIndicator from './LoadingIndicator.vue'
import {computed, nextTick, ref, watch} from 'vue'
import {onBeforeRouteLeave, onBeforeRouteUpdate, useRoute} from 'vue-router'
import {useShelfRevision,completedScan, workRevision, cardSeries,seriesCoverURL,coverURL, cardSubtitles, seriesPath} from './library'

import {collectionCount} from './CollectionData'
import {appendShelfFilters, filterValues} from './shelfFilters'
import {loadShelfPage, loadSeriesPage} from './shelfPages'
import {user} from './session'
import {rememberKeyboardLink, restoreKeyboardLink, restoreShelfScroll} from './shelfScroll'
import {vNearbyCover} from "./nearbyCover"
import ReadBadge from './ReadBadge.vue'
import SelectionActions from './SelectionActions.vue'
import type {FolderRef} from './CollectionData'

interface Card {source?:string; libraryId?:string; folder?:FolderRef; book?:{id:string;title:string;pages:number;completed?:boolean}; title:string; path:string; image?:string; subtitle?:string}
const workEndpoint = '/api/work-series'
const bookGroups=[
  {name:'系列',endpoint:'/api/series'},
  {name:'卷册',endpoint:'/api/books'},
  {name:'系列合集',endpoint:workEndpoint},
  {name:'手动合集',endpoint:'/api/manual-series'},
  {name:'目录合集',endpoint:'/api/search/collections'}
]
const groups=[
  ...bookGroups,
  {name:'书单',endpoint:'/api/search/readlists'}
]
interface Row {restore?:SearchPosition; name:string; endpoint:string; cards:Card[]; page:number; more:boolean; loading:boolean; failed:boolean}
const rows=ref<Row[]>([])
const awaitingFirstPage = computed(() => rows.value.some(row => row.loading && row.page === 1))
const subtitles = computed(() => {
  const labels = new Map<string,string>()
  for (const row of rows.value) {
    for (const [card, subtitle] of cardSubtitles(row.cards, card => card.subtitle)) {
      labels.set(card.path, subtitle)
    }
  }
  return labels
})
const route=useRoute()
const query=computed(()=>String(route.query.q || '').trim())
const tags = computed(() => ({tag:filterValues(route.query,'tag'), excludeTag:filterValues(route.query,'excludeTag')}))
const hasTags = computed(() => tags.value.tag.length + tags.value.excludeTag.length > 0)
const hasQuery = computed(() => hasTags.value || !!query.value)
let signal:AbortSignal
let entry:string
const results=ref<HTMLElement>()
const ready=ref(false)
function carousel(endpoint:string){
  return results.value?.querySelector<HTMLElement>(`[data-results="${endpoint}"]`)
}
function remember(){
  const snapshot:Record<string,SearchPosition>={}
  for(const row of rows.value){
    snapshot[row.endpoint]=row.restore ?? {pages:row.page-1,left:carousel(row.endpoint)?.scrollLeft ?? 0}
  }
  positions.save(entry,snapshot)
}
onBeforeRouteLeave(remember)
onBeforeRouteUpdate(remember)

const selected=ref<string[]>([])
const saving=ref(false)
const books=computed(()=>rows.value.flatMap(row=>row.cards.flatMap(card=>card.book ? [card.book] : [])))
const folders=computed(()=>rows.value.flatMap(row=>row.cards.flatMap(card=>card.folder ? [card.folder] : [])))
async function load(row:Row, request = signal) {
  if(row.loading)return
  row.loading=true
  row.failed=false
  try{
    const params=new URLSearchParams({q:query.value,page:String(row.page)})
    appendShelfFilters(params,tags.value)
    if (!user.value) throw Error('未登录')
    if (row.endpoint === '/api/series') {
      const data = await loadSeriesPage(user.value.id, params.toString(), request)
      if (request.aborted) return
      for (const item of data.items) {
        row.cards.push({folder:item,title:item.series,libraryId:item.libraryId,path:seriesPath(item),subtitle:item.volumes+' 卷',image:seriesCoverURL(item.libraryId,item.series)})
      }
      row.more = row.page * 24 < data.total
    } else if (row.endpoint === '/api/books') {
      const data = await loadShelfPage(user.value.id, params.toString(), request)
      if (request.aborted) return
      for (const item of data.items) {
        row.cards.push({source:item.source,libraryId:item.libraryId,book:item,title:item.title,path:'/book/'+item.id,subtitle:cardSeries(item),image:coverURL(item)})
      }
      row.more = row.page * 24 < data.total
    } else {
      const response = await fetch(row.endpoint+'?'+params, {signal:request})
      if (!response.ok) throw Error('无法加载搜索结果')
      const data = await response.json()
      if (request.aborted) return
      for (const item of data.items) {
        const path = row.endpoint === '/api/search/readlists' ? '/readlists/' : '/collections/'
        row.cards.push({title:item.name,path:path+item.id,image:item.cover?.id ? coverURL(item.cover) : undefined,
          subtitle:item.count ? collectionCount(item.count, item.editions) : undefined})
      }
      row.more = data.more ?? row.cards.length < data.total
    }
    row.page++
  }catch{if(!request.aborted)row.failed=true}
  finally{row.loading=false}
}
async function loadResults(row: Row) {
  if (row.loading) return
  const request = signal
  const saved = row.restore
  do {
    await load(row)
    if (request.aborted || row.failed) return
  } while (saved && row.more && row.page <= saved.pages)
  if (!saved) return
  await nextTick()
  if (request.aborted) return
  const element = carousel(row.endpoint)
  if (element) element.scrollLeft = saved.left
  row.restore = undefined
}
// Replace just this row once its previously visible pages are ready. Keep
// the volume selection and the other carousels mounted during matching.
watch(workRevision, async (_, __, cleanup) => {
  const row = rows.value.find(item => item.endpoint === workEndpoint)
  if (!row || !hasQuery.value) return
  const controller = new AbortController()
  cleanup(() => controller.abort())
  const request = AbortSignal.any([signal, controller.signal])
  const next: Row = {name:row.name, endpoint:row.endpoint, cards:[], page:1, more:false, loading:false, failed:false}
  const pages = row.restore?.pages ?? row.page - 1
  do {
    await load(next, request)
    if (request.aborted) return
  } while (!next.failed && next.more && next.page <= pages)
  const index = rows.value.indexOf(row)
  if (index < 0) return
  const left = row.restore?.left ?? carousel(row.endpoint)?.scrollLeft ?? 0
  rows.value[index] = next
  await nextTick()
  const element = carousel(next.endpoint)
  if (!request.aborted && element) element.scrollLeft = left
})
const refresh = ref(0)
const confirming = ref(false)
const scanRevision = useShelfRevision(computed(()=>saving.value || confirming.value))
watch([()=>route.fullPath, scanRevision, refresh],async ([path], [previousPath], cleanup)=>{
  const refreshing = path === previousPath
  if (refreshing) remember()
  const controller=new AbortController()
  cleanup(()=>controller.abort())
  signal=controller.signal
  entry=positions.key(route.fullPath)
  const snapshot=positions.get(positions.key(path, takeSearchEntry())) ?? positions.get(entry)
  ready.value=false
  if (!refreshing) selected.value=[]
  saving.value=false
  rows.value=(hasTags.value ? bookGroups : groups).map(group=>({...group,cards:[],page:1,more:false,loading:false,failed:false}))
  if(hasQuery.value) await Promise.all(rows.value.map(row => {
    row.restore = snapshot?.[row.endpoint]
    return loadResults(row)
  }))
  if(controller.signal.aborted) return
  const visible = new Set([...books.value.map(b=>b.id), ...folders.value.map(seriesPath)])
  selected.value=selected.value.filter(id=>visible.has(id))
  ready.value=true
  await nextTick()
  if (!controller.signal.aborted) {
    restoreShelfScroll(route.fullPath)
    restoreKeyboardLink(results.value)
  }
},{immediate:true})
</script>

<template>
  <article ref="results" class="wrap" :class="{'shelf-ready':ready}">
    <h1>搜索结果</h1>
    <p v-if="!hasQuery">请输入搜索词</p>
    <LoadingIndicator v-else-if="awaitingFirstPage" label="正在搜索"/>
    <p v-else-if="rows.every(row=>!row.loading && !row.failed && !row.cards.length)">没有找到匹配结果</p>
    <SelectionActions v-if="ready" search :key="route.fullPath" v-model="selected" v-model:saving="saving"
      :books="books" :series="folders" @confirming="confirming=$event" @changed="refresh++" @removed="completedScan++"/>
    <template v-for="row in rows" :key="row.endpoint">
      <section v-if="row.cards.length || row.failed" :aria-label="row.name" class="home-section">
        <h2>{{row.name}}</h2>
        <div v-if="row.cards.length" class="carousel" :data-results="row.endpoint">
          <div v-for="card in row.cards" :key="card.path" class="card search-card selectable-card">
            <label v-if="card.book || card.folder" class="cover-select"><input type="checkbox" v-model="selected" :value="card.book?.id || card.path"
              :disabled="saving" :aria-label="'选择 '+card.title"></label>
            <RouterLink :to="{path: card.path, query: row.endpoint === '/api/series' ? {...tags,q: query || undefined} : card.book ? {shelf: route.fullPath} : undefined}" @click.capture="rememberKeyboardLink">
            <div v-if="card.image" class="card-cover"><img v-nearby-cover="card.image" alt=""><ReadBadge v-if="card.book?.completed"/></div>
            <strong class="card-title" :title="card.title">{{card.title}}</strong><small v-if="subtitles.get(card.path)">{{subtitles.get(card.path)}}</small>
          </RouterLink>
          </div>
        </div>
        <LoadingIndicator v-if="row.loading" inline :label="'正在加载更多'+row.name"/>
        <p v-else-if="row.failed" role="alert">搜索失败 <button @click="loadResults(row)">重试</button></p>
        <button v-else-if="row.more" @click="loadResults(row)">加载更多{{row.name}}</button>
      </section>
    </template>
  </article>
</template>

<style scoped>
h1 {margin:0; font-size:20px}
.home-section {margin:16px 0}
.home-section h2 {margin-bottom:8px; font-size:17px}
.search-card a { display:grid; gap:6px }
</style>
