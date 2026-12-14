<script setup lang="ts">
import LoadingIndicator from './LoadingIndicator.vue'
import {ChevronLeft as PageBack, ChevronRight as PageNext} from '@lucide/vue'
import {computed,nextTick,ref,watch} from 'vue'
import {Folders, Plus} from '@lucide/vue'
import {useRoute,useRouter} from 'vue-router'
import {completedScan,libraries,seriesPath,message} from './library'
import {user} from './session'
import {restoreShelfScroll} from './shelfScroll'

interface Series { libraryId:string; series:string }
interface Collection { id:number; revision:number; name:string; series:Series[] }
const route=useRoute(), router=useRouter()
const rows=ref<Collection[]>([]), loadState=ref<'loading'|'ready'|'error'>('loading'), busy=ref(false)
const draft=ref<Collection>()
const editButton=ref<HTMLButtonElement>()
const nameInput=ref<HTMLInputElement>()
async function cancelEdit(){
 if(busy.value)return
 draft.value=undefined
 await nextTick()
 editButton.value?.focus()
}
const current=computed(()=>rows.value.find(c=>c.id===Number(route.params.id)))
const candidates=ref<Series[]>([])
const search=ref(''), page=ref(1), total=ref(0), retry=ref(0)
const loading=ref(false), error=ref('')
const editing=computed(()=>Boolean(draft.value))
const listReady=computed(()=>loadState.value==='ready' && !editing.value)
watch([listReady,loadState], ([ready,state]) => {
  if (ready || state === 'error') restoreShelfScroll(route.fullPath)
}, {flush:'post'})
const selectedKeys=computed(()=>new Set(draft.value?.series.map(seriesPath)))
const seriesField = ref<HTMLFieldSetElement>()
function turnSeriesPage(next: number) {
  seriesField.value?.focus({preventScroll:true})
  page.value = next
}
watch(loading, pending => {
  const field = seriesField.value
  if (!pending && field && document.activeElement === field) {
    field.querySelector<HTMLElement>('input[type="checkbox"], button')?.focus()
  }
}, {flush:'post'})
watch(search,()=>{page.value=1})
watch([editing,search,page,retry,completedScan],async ([open,term,currentPage],_,cleanup)=>{
 if(!open)return
 const controller=new AbortController()
 cleanup(()=>controller.abort())
 loading.value=true
 error.value=''
 candidates.value=[]
 try{
  const params=new URLSearchParams({q:term,page:String(currentPage)})
  const response=await fetch('/api/series?'+params,{signal:controller.signal})
  if(!response.ok)throw Error()
  const result=await response.json()
  if(controller.signal.aborted)return
  candidates.value=result.items
  total.value=result.total
 }catch{if(!controller.signal.aborted)error.value='无法读取系列'}
 finally{if(!controller.signal.aborted)loading.value=false}
})
function toggle(series:Series){
 if(!draft.value)return
 const key=seriesPath(series)
 draft.value.series=selectedKeys.value.has(key)
  ?draft.value.series.filter(member=>seriesPath(member)!==key)
  :[...draft.value.series,series]
}
const label=(s:Series)=>s.series+' · '+(libraries.value.find(l=>l.id===s.libraryId)?.name??'已移出的书库')

let pending:AbortController | undefined
async function refresh(){
 pending?.abort()
 const controller=new AbortController()
 pending=controller
 const id=route.params.id
 const query=id ? '?'+new URLSearchParams({id:String(id)}) : ''
 loadState.value='loading'
 try{
  const response=await fetch('/api/collections'+query,{signal:controller.signal})
  if(!response.ok)throw Error()
  const result=await response.json()
  if(controller.signal.aborted)return
  rows.value=result
  loadState.value='ready'
 }catch{
  if(!controller.signal.aborted)loadState.value='error'
 }
}
watch(()=>route.params.id, (_,__,cleanup)=>{
 draft.value=undefined
 refresh()
 cleanup(()=>{
  pending?.abort()
  draft.value=undefined
 })
},{immediate:true})
watch(completedScan, () => {
 void refresh()
})
function edit(c:Collection={id:0,revision:0,name:'',series:[]}){
 search.value=''
 page.value=1
 draft.value={...c,series:[...c.series]}
 nextTick(()=>nameInput.value?.focus())
}
async function submit(remove=false){
 const c=draft.value
 if(!c||busy.value)return
 busy.value=true
 try{
  const response=remove
   ?await fetch('/api/collections/'+c.id+'?revision='+c.revision,{method:'DELETE'})
   :await fetch('/api/collections',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(c)})
  if(draft.value!==c)return
  if(!response.ok){
   const reason=(await response.text()).trim()
   if(draft.value!==c)return
   if(response.status===409){
    await refresh()
    if(draft.value!==c)return
    draft.value=undefined
   }
   message.value=reason
   return
  }
  const path=remove?'/collections':'/collections/'+(await response.json()).id
  if(draft.value!==c)return
  draft.value=undefined
  if(route.path===path)await refresh()
  else await router.push(path)
 }catch(e){if(draft.value===c)message.value=e instanceof Error?e.message:'无法保存合集'}
 finally{busy.value=false}
}
</script>
<template><div class="wrap" :class="{'shelf-ready':listReady}">
 <template v-if="draft && user?.admin">
  <h1>{{draft.id?'编辑合集':'创建合集'}}</h1>
  <form class="list-editor" @submit.prevent="submit()" @keydown.esc="cancelEdit"><label>合集名称 <input ref="nameInput" required v-model.trim="draft.name"></label>
   <fieldset ref="seriesField" tabindex="-1"><legend>系列（已选 {{draft.series.length}}）</legend>
    <label>搜索系列 <input type="search" v-model="search"></label>
    <LoadingIndicator v-if="loading" inline label="正在加载系列"/>
    <p v-else-if="error">{{error}} <button type="button" @click="retry++">重试</button></p>
    <template v-else>
     <label class="series-choice" v-for="b in candidates" :key="seriesPath(b)"><input type="checkbox" :checked="selectedKeys.has(seriesPath(b))" @change="toggle(b)"><span>{{label(b)}}</span></label>
     <p v-if="!total">没有匹配的系列</p>
     <div v-if="total>24" class="actions"><button type="button" :disabled="page===1" @click="turnSeriesPage(page - 1)" aria-label="上一页" title="上一页" data-page-step><PageBack :size="19" aria-hidden="true"/></button><span>第 {{page}} / {{Math.ceil(total/24)}} 页</span><button type="button" :disabled="page*24>=total" @click="turnSeriesPage(page + 1)" aria-label="下一页" title="下一页" data-page-step><PageNext :size="19" aria-hidden="true"/></button></div>
    </template>
   </fieldset>
   <div v-if="draft.series.length" class="actions" style="margin: 8px 0;"><span v-for="member in draft.series" :key="seriesPath(member)" class="chip">{{label(member)}} <button type="button" @click="toggle(member)" style="padding:0 4px;border:0;background:transparent">×</button></span></div>
   <button class="primary" :disabled="busy">保存合集</button> <button type="button" :disabled="busy" @click="cancelEdit">取消</button>
   <button v-if="draft.id" type="button" :disabled="busy" @click="submit(true)">删除合集</button>
  </form>
 </template>
 <p v-else-if="loadState==='error'" role="alert">无法读取系列合集 <button @click="refresh">重试</button></p>
 <LoadingIndicator v-else-if="loadState==='loading'" label="正在加载合集"/>
 <template v-else-if="!route.params.id">
  <div class="row index-heading">
   <h1>系列合集</h1>
   <button v-if="user?.admin" ref="editButton" class="primary" @click="edit()"><Plus :size="16" aria-hidden="true"/>创建合集</button>
  </div>
  <p v-if="!rows.length" class="empty-state">暂无合集</p>
  <ul v-else class="directory">
   <li v-for="c in rows" :key="c.id"><RouterLink :to="'/collections/'+c.id"><Folders :size="19" aria-hidden="true"/>{{c.name}} <small>· {{c.series.length}} 个系列</small></RouterLink></li>
  </ul>
 </template>
 <template v-else>
  <RouterLink to="/collections">← 系列合集</RouterLink>
  <template v-if="current">
   <div class="row">
    <h1>{{current.name}}</h1>
    <RouterLink :to="{path:'/browse-series', query:{collection:String(current.id)}}">在书架浏览</RouterLink>
    <button v-if="user?.admin" ref="editButton" @click="edit(current)">编辑合集</button>
   </div>
   <p v-if="!current.series.length" class="empty-state">暂无系列</p>
   <ul v-else class="directory"><li v-for="s in current.series" :key="seriesPath(s)"><RouterLink :to="seriesPath(s)">{{label(s)}}</RouterLink></li></ul>
  </template>
  <p v-else>找不到合集</p>
 </template>
</div></template>

<style scoped src="./directory.css"></style>
<style scoped>
.wrap { overflow-wrap: anywhere; }
.row { flex-wrap: wrap; }
fieldset { min-inline-size: 0; margin: 16px 0; }
.series-choice {
  display: flex;
  gap: 10px;
  margin: 0;
  padding: 8px 0;
  cursor: pointer;
}
.series-choice input { flex: none; }
@media (max-width: 600px) {
  form > label, fieldset > label:first-of-type { display: grid; gap: 6px; margin: 0; }
  input:not([type="checkbox"]) { width: 100%; min-width: 0; }
}
</style>
