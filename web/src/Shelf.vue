<script setup lang="ts">
import {vNearbyCover} from "./nearbyCover"
import {routePage} from './pagination'
import {user} from "./session"
import SeriesMetadata from "./SeriesMetadata.vue"
import VolumeActions from "./VolumeActions.vue"
import SeriesReading from "./SeriesReading.vue"
import {computed,nextTick,ref,watch} from 'vue'
import {useRoute,useRouter} from 'vue-router'
import {completedScan,libraries,cardSeries,cardSubtitles,coverURL,scan,scanning} from './library'
import {loadShelfPage,ShelfFilterError,type ShelfCard} from './shelfPages'
import {waitForBookEdits} from './bookEdits'
import {restoreShelfScroll} from './shelfScroll'
const route=useRoute()
const router=useRouter()
const current=computed(()=>libraries.value.find(lib=>lib.id===Number(route.params.library)))
const panel = computed({
 get: () => route.query.filters === 'open',
 set: open => router.replace({query: {...route.query, filters: open ? 'open' : undefined}})
})
const tagSearch = computed({
 get: () => typeof route.query.tagSearch === 'string' ? route.query.tagSearch : '',
 set: term => router.replace({query: {...route.query, tagSearch: term || undefined}})
})
function filterValues(key: 'tag' | 'excludeTag' | 'state') {
 return [route.query[key]].flat().filter((value): value is string => typeof value === 'string')
}
const selected = computed(() => filterValues('tag'))
const excluded = computed(() => filterValues('excludeTag'))
const stateOptions = [{value:'unread',label:'未读'},{value:'reading',label:'阅读中'},{value:'read',label:'已读'}]
const states = computed(() => filterValues('state'))
const filterCount=computed(()=>selected.value.length+excluded.value.length+states.value.length)
const sort=computed({
 get:()=>String(route.query.sort || 'series'),
 set:(value:string)=>router.push({query:{...route.query,sort:value==='series'?undefined:value,page:undefined}})
})
const page=computed(() => routePage(route.query.page))

const results=ref<ShelfCard[]>([]), total=ref(0), candidates=ref<string[]>([])
const subtitles=computed(() => cardSubtitles(results.value, cardSeries))
const loading=ref(true), error=ref(''), retry=ref(0), tagError=ref(false)
const pages=computed(()=>Math.max(1,Math.ceil(total.value/24)))
const scope=computed(()=>{
 const query=new URLSearchParams()
 if(route.params.library)query.set('library',String(route.params.library))
 return query.toString()
})
const query=computed(()=>{
 const params=new URLSearchParams(scope.value)
 params.set('page',String(page.value))
 if(sort.value!=='series')params.set('sort',sort.value)
 if(route.params.series)params.set('series',String(route.params.series))
 if(route.query.q)params.set('q',String(route.query.q))
 for(const state of states.value)params.append('state',state)
 for(const tag of selected.value)params.append('tag',tag)
 for(const tag of excluded.value)params.append('excludeTag',tag)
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
 error.value=''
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
  if(!controller.signal.aborted)error.value=cause instanceof ShelfFilterError ? cause.message : '无法加载书架'
 }
 finally{
  if(!controller.signal.aborted){
   loading.value=false
   await nextTick()
   if(!controller.signal.aborted)restoreWhenReady()
  }
 }
},{immediate:true})
const tagRetry = ref(0)
const afterTag=ref(''), hasMoreTags=ref(false), tagsLoading=ref(false)
const layoutReady=computed(()=>!loading.value && !error.value && (!panel.value || (!tagsLoading.value && !tagError.value)))
const shelfGrid = ref<HTMLElement>()
function rememberKeyboardLink(event: MouseEvent) {
 if (event.detail || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return
 const link = event.currentTarget as HTMLAnchorElement
 history.replaceState({...history.state, shelfFocus: link.hash}, '')
}
function restoreWhenReady() {
 if (layoutReady.value) {
  restoreShelfScroll(route.fullPath)
  const hash = history.state?.shelfFocus
  if (typeof hash === 'string') {
   history.replaceState({...history.state, shelfFocus: null}, '')
   if (document.activeElement === document.body) {
    shelfGrid.value?.querySelector<HTMLAnchorElement>(`a[href="${CSS.escape(hash)}"]`)?.focus({preventScroll:true})
   }
  }
 }
}
const shownTags=computed(()=>[...new Set([...selected.value,...excluded.value,...candidates.value])])
const tagKey = computed(() => JSON.stringify([user.value?.id, scope.value, tagSearch.value]))
function rememberTagCount(key: string, count: number) {
 window.history.replaceState({...window.history.state, shelfTags: {key, count}}, '')
}
watch(() => route.fullPath, () => {
 // Pagination reuses the open panel in a new browser history entry.
 if (panel.value && candidates.value.length && !window.history.state?.shelfTags && !tagsLoading.value) {
  rememberTagCount(tagKey.value, candidates.value.length)
 }
}, {flush:'post'})
watch([tagSearch, scope, panel, scanRevision],()=>{afterTag.value='';candidates.value=[]})
watch([panel,scope,tagSearch,afterTag,tagRetry,scanRevision],async ([open,scopeParams,term,after],_,onCleanup)=>{
 if(!open){
  await nextTick()
  restoreWhenReady()
  return
 }
 const controller=new AbortController()
 onCleanup(()=>controller.abort())
 tagError.value=false
 tagsLoading.value=true
 if(!after)candidates.value=[]
 try{
  await waitForBookEdits()
  controller.signal.throwIfAborted()
  const params=new URLSearchParams(scopeParams)
  if(term)params.set('q',term)
  const key=tagKey.value
  const saved=window.history.state?.shelfTags
  const target=saved?.key===key ? saved.count : 0
  const items=after ? [...candidates.value] : []
  let cursor=after
  let more=false
  do {
   if(cursor)params.set('after',cursor)
   const response=await fetch('/api/shelf/tags?'+params,{signal:controller.signal})
   if(!response.ok)throw Error()
   const result=await response.json()
   if(controller.signal.aborted)return
   items.push(...result.items)
   more=result.hasMore && result.items.length>0
   cursor=items[items.length-1]
  } while(more && items.length<target)
  candidates.value=items
  hasMoreTags.value=more
  rememberTagCount(key, items.length)
 }catch{if(!controller.signal.aborted)tagError.value=true}
 finally{
  if(!controller.signal.aborted){
   tagsLoading.value=false
   await nextTick()
   if(!controller.signal.aborted)restoreWhenReady()
  }
 }
},{immediate:true})
function clearFilters() {
 const {tag, excludeTag, state, page, tagSearch, ...query} = route.query
 router.push({query})
}
function toggle(key: 'tag' | 'excludeTag' | 'state', value: string) {
 const current = filterValues(key)
 const adding = !current.includes(value)
 const query = {...route.query, page: undefined, [key]: adding ? [...current, value] : current.filter(item => item !== value)}
 if (adding && key !== 'state') {
  const opposite = key === 'tag' ? 'excludeTag' : 'tag'
  query[opposite] = filterValues(opposite).filter(item => item !== value)
 }
 router.push({query})
}
</script>
<template><div class="wrap"><div class="row"><h1>{{route.params.series || (route.query.q ? '搜索结果' : current?.name || '全部书库')}}</h1><div class="actions"><RouterLink v-if="!route.params.series" :to="{path:route.params.library?'/browse-series/'+route.params.library:'/browse-series',query:{q:route.query.q}}">按系列浏览</RouterLink><button @click="panel=!panel" :aria-expanded="panel">筛选{{filterCount ? " · "+filterCount : ""}}</button><button v-if="user?.admin" @click="scan()" :disabled="scanning">扫描全部书库</button></div></div>
<template v-if="route.params.library && route.params.series" :key="JSON.stringify([route.path, scanRevision])">
  <SeriesReading ref="seriesReading" @changed="afterSeriesProgressChange" :library="String(route.params.library)" :series="String(route.params.series)"/>
  <SeriesMetadata :library="String(route.params.library)" :series="String(route.params.series)"/>
</template>
<fieldset v-if="panel"><legend>阅读状态</legend><label v-for="option in stateOptions" :key="option.value"><input type="checkbox" :checked="states.includes(option.value)" @change="toggle('state',option.value)">{{option.label}}</label></fieldset>
<fieldset v-if="panel"><legend>标签</legend><label class="tag-search">搜索标签 <input type="search" v-model="tagSearch"></label><span class="tag-option" v-for="tag in shownTags" :key="tag"><label><input type="checkbox" :checked="selected.includes(tag)" @change="toggle('tag',tag)">{{tag}}</label><button type="button" :aria-label="'排除 '+tag" :aria-pressed="excluded.includes(tag)" @click="toggle('excludeTag',tag)">排除</button></span><button v-if="tagError" @click="tagRetry++">重新加载标签</button><span v-else-if="tagsLoading">正在查找标签…</span><button v-else-if="hasMoreTags" @click="afterTag=candidates[candidates.length-1]">更多标签</button><span v-else-if="!candidates.length">{{tagSearch?'没有匹配的标签':'尚无标签'}}</span></fieldset>
<button v-if="panel && filterCount" @click="clearFilters">清除筛选</button>
<label class="shelf-sort">排序 <select aria-label="排序" v-model="sort">
 <option value="series">默认系列顺序</option>
 <option value="title">书名升序</option>
 <option value="title-desc">书名降序</option>
 <option value="newest">最近入库优先</option>
 <option value="oldest">最早入库优先</option>
</select></label>
<VolumeActions select-all-label="全选本页" :key="query" v-model="selectedBooks" v-model:saving="savingSelection" :books="results" @changed="afterVolumeProgressChange"/>
<p v-if="error" role="alert">{{error}} <button @click="retry++">重试</button></p>
<p v-else-if="loading">正在加载书架…</p>
<template v-else><p v-if="total">{{total}} 本书</p><div ref="shelfGrid" class="grid" :class="{'shelf-ready':layoutReady}"><div class="volume-card" v-for="b in results" :key="b.id">
<label class="cover-select"><input type="checkbox" v-model="selectedBooks" :value="b.id" :aria-label="'选择 '+b.title" :disabled="savingSelection"></label>
<RouterLink class="card" @click.capture="rememberKeyboardLink" :to="'/book/'+b.id"><img v-nearby-cover="coverURL(b)" alt=""><strong class="card-title" :title="b.title">{{b.title}}</strong><small class="card-meta"><span v-if="subtitles.get(b)" class="series-name" :title="subtitles.get(b)">{{subtitles.get(b)}}</span><span>{{subtitles.get(b) ? '· ' : ''}}{{b.pages}} 页</span></small></RouterLink></div></div>
<template v-if="!total">
  <p>没有找到书籍</p>
  <button v-if="!panel && filterCount" @click="clearFilters">清除筛选</button>
</template>
<nav v-if="pages>1" aria-label="书架分页"><RouterLink v-if="page>1" :to="{query:{...route.query,page:String(page-1)}}">上一页</RouterLink><span>第 {{page}} / {{pages}} 页</span><RouterLink v-if="page<pages" :to="{query:{...route.query,page:String(page+1)}}">下一页</RouterLink></nav>
</template></div></template>

<style scoped>
.row { flex-wrap: wrap; }
.row h1 { overflow-wrap: anywhere; max-width: 100%; }
.shelf-sort { display:inline-flex; align-items:center; gap:8px; margin-top:12px; }
.card-meta { display:flex; align-items:baseline; gap:4px; min-width:0; }
.series-name { overflow:hidden; text-overflow:ellipsis; white-space:nowrap; }
.card-meta > :last-child { flex:none; }
.volume-card { position:relative; min-width:0 }
.tag-search { display:flex; align-items:center; gap:8px; margin:0 0 8px; }
.tag-search input { min-width:0; flex:1; max-width:24rem; }
.tag-option { display: inline-flex; align-items: center; gap: 6px; margin: 4px; padding: 3px 4px 3px 8px; border: 1px solid #555; border-radius: 6px; }
.tag-option label { margin: 0; overflow-wrap: anywhere; }
.tag-option button { font-size: .85rem; white-space: nowrap; flex-shrink: 0; }
.tag-option button[aria-pressed="true"] { background: #ffd38b; color: #251d12; }
</style>
