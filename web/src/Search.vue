<script lang="ts">
import {historyPositions} from './shelfScroll'
interface SearchPosition {pages:number; left:number}
const positions = historyPositions<Record<string, SearchPosition>>()
</script>

<script setup lang="ts">
import {computed, nextTick, ref, watch} from 'vue'
import {onBeforeRouteLeave, onBeforeRouteUpdate, useRoute} from 'vue-router'
import {completedScan, cardSeries,coverURL, libraries, seriesPath} from './library'

import {loadShelfPage, loadSeriesPage} from './shelfPages'
import {user} from './session'
import {restoreShelfScroll} from './shelfScroll'
import {vNearbyCover} from "./nearbyCover"
import VolumeActions from './VolumeActions.vue'

interface Card {libraryId?:number; book?:{id:string;pages:number}; title:string; path:string; image?:string; subtitle?:string}
const groups=[
  {name:'系列',endpoint:'/api/series'},
  {name:'卷册',endpoint:'/api/shelf'},
  {name:'系列合集',endpoint:'/api/search/collections'},
  {name:'阅读列表',endpoint:'/api/search/readlists'}
]
interface Row {restore?:SearchPosition; name:string; endpoint:string; cards:Card[]; page:number; more:boolean; loading:boolean; failed:boolean}
const rows=ref<Row[]>([])
const awaitingFirstPage = computed(() => rows.value.some(row => row.loading && row.page === 1))
const subtitles = computed(() => {
  const labels = new Map<string,string>()
  const names = new Map(libraries.value.map(library => [library.id, library.name]))
  for (const row of rows.value) {
    const firstLibrary = new Map<string,number>()
    const ambiguous = new Set<string>()
    for (const card of row.cards) {
      if (card.libraryId === undefined) continue
      const previous = firstLibrary.get(card.title)
      if (previous !== undefined && previous !== card.libraryId) ambiguous.add(card.title)
      firstLibrary.set(card.title, card.libraryId)
    }
    for (const card of row.cards) {
      const name = card.libraryId && ambiguous.has(card.title) ? names.get(card.libraryId) : undefined
      labels.set(card.path, [name, card.subtitle].filter(Boolean).join(' · '))
    }
  }
  return labels
})
const route=useRoute()
const query=computed(()=>String(route.query.q || '').trim())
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
async function load(row:Row) {
  if(row.loading)return
  const request=signal
  row.loading=true
  row.failed=false
  try{
    const params=new URLSearchParams({q:query.value,page:String(row.page)})
    if (!user.value) throw Error('未登录')
    if (row.endpoint === '/api/series') {
      const data = await loadSeriesPage(user.value.id, params.toString(), request)
      if (request.aborted) return
      for (const item of data.items) {
        row.cards.push({title:item.series,libraryId:item.libraryId,path:seriesPath(item),subtitle:item.volumes+' 卷',image:coverURL({id:item.coverId,modified:item.modified})})
      }
      row.more = row.page * 24 < data.total
    } else if (row.endpoint === '/api/shelf') {
      const data = await loadShelfPage(user.value.id, params.toString(), request)
      if (request.aborted) return
      for (const item of data.items) {
        row.cards.push({libraryId:item.libraryId,book:{id:item.id,pages:item.pages},title:item.title,path:'/book/'+item.id,subtitle:cardSeries(item),image:coverURL(item)})
      }
      row.more = row.page * 24 < data.total
    } else {
      const response = await fetch(row.endpoint+'?'+params, {signal:request})
      if (!response.ok) throw Error('无法加载搜索结果')
      const data = await response.json()
      if (request.aborted) return
      for (const item of data.items) {
        row.cards.push({title:item.name,path:row.endpoint.replace('/api/search','')+'/'+item.id})
      }
      row.more = data.more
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
  if (row.endpoint === '/api/shelf') {
    const visible = new Set(row.cards.map(card => card.book?.id))
    selected.value = selected.value.filter(id => visible.has(id))
  }
  row.restore = undefined
}
const scanRevision = ref(completedScan.value)
watch([completedScan, saving], ([revision, busy]) => {
  if (!busy) scanRevision.value = revision
})
watch([()=>route.fullPath, scanRevision],async ([path], [previousPath], cleanup)=>{
  const refreshing = path === previousPath
  if (refreshing) remember()
  const controller=new AbortController()
  cleanup(()=>controller.abort())
  signal=controller.signal
  entry=positions.key(route.fullPath)
  const snapshot=positions.get(entry)
  ready.value=false
  if (!refreshing) selected.value=[]
  saving.value=false
  rows.value=groups.map(group=>({...group,cards:[],page:1,more:false,loading:false,failed:false}))
  if(query.value) await Promise.all(rows.value.map(row => {
    row.restore = snapshot?.[row.endpoint]
    return loadResults(row)
  }))
  if(controller.signal.aborted) return
  ready.value=true
  await nextTick()
  if(!controller.signal.aborted) restoreShelfScroll(route.fullPath)
},{immediate:true})
</script>

<template>
  <article ref="results" class="wrap" :class="{'shelf-ready':ready}">
    <h1>搜索结果<span v-if="query"> · {{query}}</span></h1>
    <p v-if="!query">请输入搜索词</p>
    <p v-else-if="awaitingFirstPage" role="status">正在搜索…</p>
    <p v-else-if="rows.every(row=>!row.loading && !row.failed && !row.cards.length)">没有找到匹配结果</p>
    <template v-for="row in rows" :key="row.endpoint">
      <section v-if="row.cards.length || row.failed" :aria-label="row.name" class="home-section">
        <h2>{{row.name}}</h2>
        <VolumeActions select-all-label="全选已加载卷册" v-if="row.endpoint==='/api/shelf' && !row.restore" :key="query" v-model="selected" v-model:saving="saving"
          :books="row.cards.flatMap(card=>card.book ? [card.book] : [])"/>
        <div v-if="row.cards.length" class="carousel" :data-results="row.endpoint">
          <div v-for="card in row.cards" :key="card.path" class="card search-card">
            <input v-if="card.book" type="checkbox" v-model="selected" :value="card.book.id"
              :disabled="saving" :aria-label="'选择 '+card.title">
            <RouterLink :to="card.path">
            <img v-if="card.image" v-nearby-cover="card.image" alt="">
            <strong class="card-title" :title="card.title">{{card.title}}</strong><small v-if="subtitles.get(card.path)">{{subtitles.get(card.path)}}</small>
          </RouterLink>
          </div>
        </div>
        <p v-if="row.loading" role="status">正在加载更多{{row.name}}…</p>
        <p v-else-if="row.failed" role="alert">搜索失败 <button @click="loadResults(row)">重试</button></p>
        <button v-else-if="row.more" @click="loadResults(row)">加载更多{{row.name}}</button>
      </section>
    </template>
  </article>
</template>

<style scoped>
h1 { overflow-wrap: anywhere; }
.search-card { position:relative }
.search-card a { display:grid; gap:6px }
.search-card input { position:absolute; top:4px; left:4px; width:22px; height:22px; margin:0; accent-color:#efad37 }
</style>
