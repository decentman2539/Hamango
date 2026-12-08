<script lang="ts">
import {historyPositions} from './shelfScroll'
const positions = historyPositions<Record<string, number>>()
</script>

<script setup lang="ts">
import {routePage} from './pagination'
import {computed,nextTick,watch,ref,onUnmounted,type ObjectDirective} from 'vue'
import {coverURL,seriesPath,type Book} from './library'

import {restoreShelfScroll} from './shelfScroll'
import {waitForLibraryWrites} from './bookEdits'
import {onBeforeRouteLeave, onBeforeRouteUpdate, useRoute, useRouter} from 'vue-router'
const route=useRoute()
const router=useRouter()
const props=defineProps<{historyOnly?:boolean}>()
type Card=Pick<Book,'id'|'title'|'series'|'pages'|'libraryId'|'modified'>
interface HistoryEntry {book:Card;page:number;readAt:number}
const history=ref<HistoryEntry[]>([]), ongoing=ref<HistoryEntry[]>([])
const newest=ref<Card[]>([]),series=ref<Card[]>([])
const error=ref(''), loading=ref(true), retry=ref(0), hasNext=ref(false)
const page=computed(()=>routePage(route.query.page, 10_000_000))
const nearbyCovers = new IntersectionObserver(entries => {
  for (const entry of entries) {
    if (!entry.isIntersecting) continue
    const image = entry.target as HTMLImageElement
    image.src = image.dataset.cover!
    nearbyCovers.unobserve(image)
  }
}, {rootMargin:'320px 0px'})
const vHistoryCover: ObjectDirective<HTMLImageElement, string> = {
  mounted(image, {value}) {
    image.dataset.cover = value
    nearbyCovers.observe(image)
  },
  updated(image, {value, oldValue}) {
    if (value === oldValue) return
    image.dataset.cover = value
    if (image.hasAttribute('src')) image.src = value
  },
  unmounted(image) { nearbyCovers.unobserve(image) }
}
onUnmounted(() => nearbyCovers.disconnect())
const dashboard = ref<HTMLElement>()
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
function refresh(){retry.value++}
watch([()=>props.historyOnly,page,retry],async ([historyOnly,currentPage],_,cleanup)=>{
 entry = positions.key(route.fullPath)
 const controller=new AbortController()
 cleanup(()=>controller.abort())
 error.value=''
 loading.value=true
 hasNext.value=false
 history.value=[];ongoing.value=[];newest.value=[];series.value=[]
 try{
  const url=historyOnly?'/api/history?page='+currentPage:'/api/dashboard'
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
    hasNext.value = data.hasNext
  }
  else {history.value=data.recent;ongoing.value=data.continue;newest.value=data.books;series.value=data.series}
 }catch{if(!controller.signal.aborted)error.value=historyOnly?'无法读取阅读记录':'无法加载主页'}
 finally{
  if(!controller.signal.aborted){
   loading.value=false
   if(!error.value){
    await nextTick()
    if (controller.signal.aborted) return
    const offsets = positions.get(entry)
    if (offsets) {
      dashboard.value?.querySelectorAll<HTMLElement>('[data-home-row]').forEach(row => {
        row.scrollLeft = offsets[row.dataset.homeRow!] ?? 0
      })
    }
    restoreShelfScroll(route.fullPath)
   }
  }
 }
},{immediate:true})
const sections=computed(()=>[
  {name:'继续阅读',items:ongoing.value.map(e=>({book:e.book,title:e.book.title,link:'/book/'+e.book.id+'/read',progress:e.page,note:'第 '+e.page+' 页 / '+e.book.pages+' 页'}))},
  {name:'最近添加的书籍',items:newest.value.map(b=>({book:b,title:b.title,link:'/book/'+b.id,note:b.series}))},
  {name:'最近添加的系列',items:series.value.map(b=>({book:b,title:b.series,link:seriesPath(b),note:''}))},
  {name:'最近阅读的书籍',items:history.value.map(e=>({book:e.book,title:e.book.title,link:'/book/'+e.book.id,note:e.page>=e.book.pages?'已读完':'第 '+e.page+' 页'}))}
].filter(section => section.items.length > 0))
</script>
<template>
<div ref="dashboard" class="wrap" :class="{'shelf-ready':!loading && !error}">
  <div class="row"><h1>{{props.historyOnly?'历史记录':'主页'}}</h1><RouterLink to="/library">我的书库 →</RouterLink></div>
  <p v-if="error" role="alert">{{error}} <button @click="refresh">重试</button></p>
  <template v-if="historyOnly">
    <p v-if="loading" role="status">正在加载阅读记录…</p>
    <p v-else-if="!error && !history.length">暂无阅读记录</p>
    <ol class="history"><li v-for="entry in history" :key="entry.book.id">
      <RouterLink :to="'/book/'+entry.book.id+'/read'"><img v-history-cover="coverURL(entry.book)" alt="" width="54" height="81"><span><strong class="card-title" :title="entry.book.title">{{entry.book.title}}</strong><small>{{entry.page>=entry.book.pages?'已读完':'第 '+entry.page+' 页'}} · {{entry.book.pages}} 页</small></span></RouterLink>
      <time v-if="entry.readAt">{{new Date(entry.readAt).toLocaleString()}}</time>
    </li></ol>
    <nav v-if="page>1 || hasNext" aria-label="历史分页"><RouterLink v-if="page>1" :to="{query:{page:String(page-1)}}">上一页</RouterLink><span>第 {{page}} 页</span><RouterLink v-if="hasNext" :to="{query:{page:String(page+1)}}">下一页</RouterLink></nav>
  </template>
  <template v-else>
    <p v-if="loading">正在加载书库…</p>
    <p v-else-if="!error && !sections.length">书库中还没有书籍</p>
    <section v-for="section in sections" :key="section.name" class="home-section">
    <h2>{{section.name}}</h2>
    <div class="carousel" :data-home-row="section.name"><RouterLink v-for="item in section.items" :key="item.link" :to="item.link" class="card">
      <div class="card-cover">
        <img :src="coverURL(item.book)" alt="" loading="lazy">
        <progress v-if="'progress' in item" :value="Number(item.progress)" :max="item.book.pages" :aria-label="item.title+' 阅读进度'"></progress>
      </div>
      <strong :title="item.title">{{item.title}}</strong><small v-if="item.note">{{item.note}}</small>
    </RouterLink></div>
  </section></template>
</div>
</template>

<style scoped>
.history a {min-width: 0; overflow-wrap: anywhere}
.history img {aspect-ratio: 2 / 3; object-fit: contain; flex-shrink: 0}
@media (max-width: 600px) {
  .carousel .card strong {
    display: -webkit-box;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 2;
    overflow: hidden;
  }
  .history li {display: grid; gap: 4px; justify-content: stretch}
  .history time {margin-inline-start: 70px}
}
.card-cover {position: relative}
.card-cover img {display: block}
.card-cover progress {
  position: absolute;
  inset: auto 0 0;
  width: 100%;
  height: 5px;
  border: 0;
  border-radius: 0 0 4px 4px;
  overflow: hidden;
  background: #424242;
}
progress::-webkit-progress-bar {background: #424242}
progress::-webkit-progress-value {background: #efad37}
progress::-moz-progress-bar {background: #efad37}
</style>
