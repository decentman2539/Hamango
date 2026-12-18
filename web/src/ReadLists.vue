<script setup lang="ts">
import LoadingIndicator from './LoadingIndicator.vue'
import CatalogPagination from './CatalogPagination.vue'
import {ChevronLeft as PageBack, ChevronRight as PageNext} from '@lucide/vue'
import {vNearbyCover} from './nearbyCover'
import {routePage} from './pagination'
import {computed, nextTick, ref, watch} from 'vue'
import {List, Plus, Upload} from '@lucide/vue'
import {useRoute, useRouter} from 'vue-router'
import {completedScan,cardSeries,cardSubtitles,message,coverURL,type Book} from './library'
import {user} from './session'
import {rememberKeyboardLink, restoreKeyboardLink, restoreShelfScroll} from './shelfScroll'
import {waitForBookEdits, waitForLibraryWrites} from './bookEdits'
import ReadListImport from './ReadListImport.vue'
import {getSummaries,saveReadList,type ListSummary} from './readlists'

const route = useRoute()
const router = useRouter()
const lists = ref<ListSummary[]>([])
const loadState = ref<'loading' | 'ready' | 'error'>('loading')
const busy = ref(false)
const newName = ref('')
const panel = ref<'create' | 'import'>()
const panelBody = ref<HTMLElement>()
const createButton = ref<HTMLButtonElement>()
const importButton = ref<HTMLButtonElement>()
const importer = ref<InstanceType<typeof ReadListImport>>()
const panelBusy = computed(() => busy.value || importer.value?.busy)
async function togglePanel(next: 'create' | 'import') {
  if (panelBusy.value) return
  if (panel.value === next) {
    panel.value = undefined
    const trigger = next === 'create' ? createButton : importButton
    trigger.value?.focus()
    return
  }
  panel.value = next
  await nextTick()
  panelBody.value?.querySelector('input')?.focus()
}
const addition = ref('')
const selected = computed(() => lists.value.find(list => list.id === Number(route.params.id)))
type Card = Pick<Book,'id'|'title'|'series'|'modified'|'libraryId'> & {source?:string}
const search=ref(''), candidatePage=ref(1)
const total=ref<number>(), candidates=ref<Card[]>([]), cards=ref<Card[]>([])
const candidateSubtitles = computed(() => cardSubtitles(candidates.value, cardSeries))
const candidateError=ref(''), memberError=ref('')
const retryCandidates = ref(0), retryMembers = ref(0)
const candidatePrompt = computed(() => {
  if (candidateError.value) return '搜索失败'
  if (total.value === 0) return search.value.trim() ? '未找到卷册' : '暂无可添加的卷册'
  return '选择书籍'
})
const byID=computed(()=>new Map(cards.value.map(book=>[book.id,book])))
const memberSubtitles = computed(() => cardSubtitles(cards.value, () => undefined))
const memberOffset=computed(()=>(memberPage.value-1)*24)
const reading=ref<{bookId:string;page:number}>()
const members=ref<string[]>([])
const membersLoading=ref(false)
const listReady = computed(() => loadState.value === 'ready' &&
  (!route.params.id || (!!selected.value && !membersLoading.value && !memberError.value)))
const memberList = ref<HTMLOListElement>()
watch([listReady,loadState,memberError], ([ready,state,failed]) => {
  if (ready || state === 'error' || failed || (state === 'ready' && !selected.value)) restoreShelfScroll(route.fullPath)
  if (ready && memberList.value) restoreKeyboardLink(memberList.value)
}, {flush: 'post'})
const memberPages=computed(()=>Math.max(1,Math.ceil((selected.value?.count??0)/24)))
const memberPage = computed(() => Math.min(routePage(route.query.page, Number.MAX_SAFE_INTEGER), memberPages.value))
watch([selected, memberPage, () => route.query.page], ([list, page, requested]) => {
  if (!list) return
  const canonical = page > 1 ? String(page) : undefined
  if (requested !== canonical) {
    router.replace({path: route.path, query: {...route.query, page: canonical}, hash: route.hash})
  }
})
function readerLink(bookID:string) {
  return {path:'/book/'+bookID+'/read', query:{list:selected.value?.id, listPage:memberPage.value > 1 ? memberPage.value : undefined}}
}
watch(()=>route.params.id,()=>{search.value='';candidatePage.value=1;panel.value=undefined})
watch(search,()=>{candidatePage.value=1})
watch([selected,memberPage,retryMembers],async ([list,page],[previousList,previousPage],cleanup)=>{
 const controller=new AbortController()
 cleanup(()=>controller.abort())
 if (!list || list.id !== previousList?.id || page !== previousPage) {
  cards.value=[]
  members.value=[]
 }
 membersLoading.value=Boolean(list)
 reading.value=undefined
 memberError.value=''
 if(!list)return
 try{
  await waitForLibraryWrites()
  controller.signal.throwIfAborted()
  const response=await fetch('/api/readlists/'+list.id+'/members?page='+page,{signal:controller.signal})
  if(!response.ok)throw Error()
  const result=await response.json()
  if(!controller.signal.aborted){cards.value=result.cards;members.value=result.ids;reading.value=result.reading}
 }catch{
  if(!controller.signal.aborted){
   cards.value=[]
   members.value=[]
   memberError.value='无法读取书单成员'
  }
 }finally{if(!controller.signal.aborted)membersLoading.value=false}
},{immediate:true})
watch([selected,search,candidatePage,retryCandidates],async ([list,q,page],[previousList,previousQuery,previousPage],cleanup)=>{
 const controller=new AbortController()
 cleanup(()=>controller.abort())
 if (list !== previousList || q !== previousQuery) total.value=undefined
 const previousChoice = list?.id === previousList?.id && q === previousQuery && page === previousPage ? addition.value : ''
 candidates.value=[];addition.value='';candidateError.value=''
 if(!list || !user.value?.admin)return
 try{
  await waitForBookEdits()
  controller.signal.throwIfAborted()
  const params=new URLSearchParams({q,page:String(page),excludeList:String(list.id)})
  const response=await fetch('/api/books?'+params,{signal:controller.signal})
  if(!response.ok)throw Error()
  const result=await response.json()
  if(controller.signal.aborted)return
  candidates.value=result.items
  if (previousChoice && candidates.value.some(book => book.id === previousChoice)) addition.value=previousChoice
  total.value=result.total
  candidatePage.value=Math.min(candidatePage.value,Math.max(1,Math.ceil(result.total/24)))
 }catch{if(!controller.signal.aborted)candidateError.value='无法搜索卷册'}
},{immediate:true})

let pending: AbortController | undefined
async function refresh() {
  pending?.abort()
  const controller = new AbortController()
  pending = controller
  if (loadState.value !== 'ready') loadState.value = 'loading'
  try {
    const result = await getSummaries(route.params.id as string | undefined, controller.signal)
    if (controller.signal.aborted) return
    lists.value = result
    loadState.value = 'ready'
  } catch {
    if (!controller.signal.aborted) loadState.value = 'error'
  }
}
let viewRevision = 0
watch(() => route.params.id, (_, __, cleanup) => {
  busy.value = false
  lists.value = []
  loadState.value = 'loading'
  refresh()
  cleanup(() => {
    viewRevision++
    pending?.abort()
  })
}, {immediate: true})

watch(completedScan, () => { void refresh() })

async function create() {
 if (busy.value) return
 const revision = viewRevision
 busy.value=true
 try {
  const list=await saveReadList({id:0,revision:0,name:newName.value,books:[]})
  if (revision !== viewRevision) return
  newName.value=''
  await router.push('/readlists/'+list.id)
 }catch(e){if (revision === viewRevision) message.value=e instanceof Error?e.message:'创建书单失败'}
 finally{if (revision === viewRevision) busy.value=false}
}
const editMode=ref<'rename'|'delete'>()
const editName=ref('')
watch(() => selected.value?.id, () => { editMode.value = undefined })
async function editList(){
 const revision = viewRevision
 const list=selected.value
 if(!list || !editMode.value || busy.value)return
 const remove=editMode.value==='delete'
 const submittedName = editName.value
 message.value = ''
 busy.value=true
 try{
  const response=await fetch('/api/readlists/'+list.id+'?revision='+list.revision,{
   method:remove?'DELETE':'PATCH',headers:{'Content-Type':'application/json'},
   body:remove?undefined:JSON.stringify({name:submittedName})
  })
  if(!response.ok)throw Error((await response.text()).trim())
  if (revision !== viewRevision) return
  if (remove) await router.replace('/shared-lists')
  else if (editName.value === submittedName) editMode.value = undefined
 }catch(e){
  if (revision === viewRevision) {
   if (remove) editMode.value = undefined
   message.value = e instanceof Error && e.message ? e.message : '无法修改书单'
  }
 }
 finally{
  if (revision === viewRevision) await refresh()
  if (revision === viewRevision) busy.value=false
 }
}
async function change(book:string, action:'add'|'up'|'down'|'remove'){
 const revision = viewRevision
 const list=selected.value
 if(!list || busy.value)return
 busy.value=true
 try{
  const response=await fetch('/api/readlists/'+list.id+'/members',{
   method:'PATCH', headers:{'Content-Type':'application/json'},
   body:JSON.stringify({revision:list.revision,book,action})
  })
  if(!response.ok)throw Error((await response.text()).trim())
 }catch(e){if (revision === viewRevision) message.value=e instanceof Error?e.message:'保存书单失败'}
 finally{
  if (revision === viewRevision) await refresh()
  if (revision === viewRevision) busy.value=false
 }
}
</script>

<template>
<div class="wrap" :class="{'shelf-ready': listReady}">
  <p v-if="loadState==='error'" role="alert">无法加载共享书单 <button @click="refresh">重试</button></p>
  <LoadingIndicator v-else-if="loadState==='loading'" label="正在加载共享书单"/>
  <template v-else-if="!route.params.id">
    <div class="row index-heading">
      <h1>共享书单</h1>
      <div v-if="user?.admin" class="actions">
        <button ref="importButton" :disabled="panelBusy" :aria-expanded="panel==='import'" @click="togglePanel('import')"><Upload :size="16" aria-hidden="true"/>导入 CBL</button>
        <button ref="createButton" class="primary" :disabled="panelBusy" :aria-expanded="panel==='create'" @click="togglePanel('create')"><Plus :size="16" aria-hidden="true"/>新建列表</button>
      </div>
    </div>
    <div v-if="user?.admin && panel" ref="panelBody" class="list-editor" @keydown.esc="!busy && togglePanel(panel)">
      <form v-if="panel==='create'" class="actions" @submit.prevent="create">
        <label>列表名称 <input v-model="newName" required></label>
        <button class="primary" :disabled="busy || !newName.trim()">创建列表</button>
        <button type="button" :disabled="busy" @click="togglePanel('create')">取消</button>
      </form>
      <ReadListImport v-else ref="importer" @created="id => router.push('/readlists/' + id)"/>
    </div>
    <ul class="directory"><li v-for="list in lists" :key="list.id">
      <RouterLink :to="'/readlists/'+list.id"><List :size="19" aria-hidden="true"/>{{list.name}} <small>· {{list.count}} 本书</small></RouterLink>
    </li></ul>
    <p v-if="!lists.length && !panel" class="empty-state">暂无共享书单</p>
  </template>
  <template v-else-if="selected">
    <RouterLink to="/shared-lists">← 共享书单</RouterLink>
    <div class="row list-title catalog-title">
      <h1 :title="selected.name">{{selected.name}}</h1>
      <CatalogPagination top :page="memberPage" :pages="memberPages" label="书单分页"/>
    </div>
    <div class="actions">
      <RouterLink :to="{path:'/library', query:{readList:String(selected.id)}}">在书架浏览</RouterLink>
      <a v-if="selected.count" :href="`/api/readlists/${selected.id}/cbl`" download>导出 CBL</a>
      <div v-if="user?.admin && !editMode" class="actions">
        <button :disabled="busy" @click="editName=selected.name;editMode='rename'">重命名</button>
        <button :disabled="busy" @click="editMode='delete'">删除书单</button>
      </div>
    </div>
    <RouterLink v-if="reading?.bookId" class="primary" :to="readerLink(reading.bookId)">
      {{reading.page?'继续阅读':'开始阅读'}}
    </RouterLink>
    <form v-if="editMode" class="actions" @submit.prevent="editList">
      <label v-if="editMode==='rename'">新书单名称 <input required v-model.trim="editName"></label>
      <span v-else>确定删除《{{selected.name}}》？书库中的卷册会保留。</span>
      <button :disabled="busy || (editMode==='rename' && !editName)">{{editMode==='rename'?'保存名称':'确认删除'}}</button>
      <button type="button" :disabled="busy" @click="editMode=undefined">取消</button>
    </form>
    <form v-if="user?.admin" class="actions" @submit.prevent="change(addition,'add')">
      <label>搜索卷册 <input type="search" v-model="search"></label>
      <div class="volume-field"><label for="readlist-volume">卷册</label> <select id="readlist-volume" v-model="addition" :disabled="!candidates.length" required><option value="" disabled>{{candidatePrompt}}</option>
        <option v-for="book in candidates" :key="book.id" :value="book.id">{{[candidateSubtitles.get(book), book.title].filter(Boolean).join(' · ')}}</option>
      </select></div>
      <LoadingIndicator v-if="!candidates.length && total!==0 && !candidateError" inline label="正在加载卷册"/>
      <button :disabled="busy || !addition">添加卷册</button>
      <template v-if="total !== undefined && total>24"><button type="button" :disabled="candidatePage===1" @click="candidatePage--" aria-label="上一页候选" title="上一页候选" data-page-step><PageBack :size="19" aria-hidden="true"/></button><span>{{candidatePage}} / {{Math.ceil(total/24)}}</span><button type="button" :disabled="candidatePage*24>=total" @click="candidatePage++" aria-label="下一页候选" title="下一页候选" data-page-step><PageNext :size="19" aria-hidden="true"/></button></template>
    </form>
    <p v-if="candidateError" role="alert">{{candidateError}} <button @click="retryCandidates++">重试</button></p>
    <p v-if="memberError" role="alert">{{memberError}} <button @click="retryMembers++">重试</button></p>
    <LoadingIndicator v-if="membersLoading && !members.length" label="正在加载书单成员"/>
    <ol ref="memberList" :start="memberOffset+1" class="lists"><li v-for="(id,i) in members" :key="id">
      <div class="actions"><template v-if="byID.has(id)">
        <img v-nearby-cover="coverURL(byID.get(id)!)" alt="" width="48" height="68">
        <RouterLink :to="readerLink(id)" @click.capture="rememberKeyboardLink">{{byID.get(id)?.title}}<template v-if="memberSubtitles.get(byID.get(id)!)"> · {{memberSubtitles.get(byID.get(id)!)}}</template></RouterLink>
      </template><span v-else>书籍已移出书库</span>
      <div class="member-controls" v-if="user?.admin">
        <button :disabled="busy || membersLoading || memberOffset+i===0" @click="change(id,'up')">上移</button>
        <button :disabled="busy || membersLoading || memberOffset+i===selected.count-1" @click="change(id,'down')">下移</button>
        <button :disabled="busy || membersLoading" @click="change(id,'remove')">移出</button>
      </div></div>
    </li></ol>
    <CatalogPagination :page="memberPage" :pages="memberPages" label="书单分页"/>
    <p v-if="!selected.count">列表中暂无卷册</p>
  </template>
  <p v-else>共享书单不存在</p>
</div>
</template>

<style scoped src="./directory.css"></style>
<style scoped>
.wrap { overflow-wrap: anywhere; }
.row { flex-wrap: wrap; gap: 8px 18px; }
.row h1 { min-width: 0; margin:0; }
.list-title { margin:4px 0 12px; flex-wrap:nowrap; }
ol img { object-fit: contain; }
a.primary { margin: 8px 0 16px; }
.volume-field { min-width: 0; max-width: 100%; display: flex; align-items: center; gap: 8px; }
.volume-field select { min-width: 0; max-width: 32rem; flex: 1; }
.volume-field label { flex: none; }
.lists .actions > a { flex: 1; min-width: 0; justify-content: flex-start; }
@media (max-width: 600px) {
  .actions, nav { gap: 8px; }
  form.actions :is(label, .volume-field) { display: grid; gap: 4px; width: 100%; }
  form.actions :is(select, input) { width: 100%; max-width: 100%; }
  ol { padding-inline-start: 28px; }
  ol .actions { display: grid; grid-template-columns: auto minmax(0, 1fr); }
  .member-controls { grid-column: 1 / -1; }
  nav { height: auto; flex-wrap: wrap; padding: 8px; }
}
.member-controls { display: flex; flex-wrap: wrap; gap: 6px; }
</style>
