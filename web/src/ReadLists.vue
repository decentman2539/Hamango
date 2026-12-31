<script setup lang="ts">
import LoadingIndicator from './LoadingIndicator.vue'
import ViewportPager from './ViewportPager.vue'
import CatalogPagination from './CatalogPagination.vue'
import {vNearbyCover} from './nearbyCover'
import {routePage} from './pagination'
import {waitForLibraryWrites} from './bookEdits'
import {computed, onBeforeUnmount, ref, watch} from 'vue'
import {ArrowLeft, ArrowUp, ArrowDown, BookOpen, BookPlus, ChevronRight, Download, Library, ListOrdered, LockKeyhole, Plus, Settings2, Trash2, Upload, UsersRound} from '@lucide/vue'
import {useRoute, useRouter} from 'vue-router'
import {completedScan,cardSeries,cardSubtitles,message,coverURL,type Book} from './library'
import {rememberKeyboardLink, restoreKeyboardLink, restoreShelfScroll} from './shelfScroll'
import ReadListImport from './ReadListImport.vue'
import AdminDialog from './AdminDialog.vue'
import CollectionEditor from './CollectionEditor.vue'
import ReadListDialog from './ReadListDialog.vue'
import {getSummaries,type ListSummary} from './readlists'

const route = useRoute()
const router = useRouter()
const lists = ref<ListSummary[]>([])
const loadState = ref<'loading' | 'ready' | 'error'>('loading')
const busy = ref(false)
const panel = ref<'create'|'import'|'pick'|'edit'>()
const importer = ref<InstanceType<typeof ReadListImport>>()
const isPublic = computed(()=>route.query.view==='public')
const mine = computed(()=>lists.value.filter(l=>l.owned))
const others = computed(()=>lists.value.filter(l=>!l.owned))
const shown = computed(()=>isPublic.value ? others.value : mine.value)
const back = computed(()=>selected.value?.owned ? '/shared-lists' : '/shared-lists?view=public')
const selected = computed(() => lists.value.find(list => list.id === Number(route.params.id)))
type Card = Pick<Book,'id'|'title'|'series'|'modified'|'libraryId'> & {source?:string}
const cards=ref<Card[]>([])
const memberError=ref('')
const retryMembers = ref(0)
const byID=computed(()=>new Map(cards.value.map(book=>[book.id,book])))
const memberSubtitles = computed(() => cardSubtitles(cards.value, cardSeries))
const memberOffset=computed(()=>(memberPage.value-1)*24)
const reading=ref<{bookId:string;page:number}>()
const members=ref<string[]>([])
const membersLoading=ref(false)
const nextMemberPage=ref(0)
const loadingMoreMembers=ref(false)
const moreMembersError=ref(false)
let memberMoreController: AbortController | undefined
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
watch([selected,memberPage,retryMembers],async ([list,page],[previousList,previousPage],cleanup)=>{
 const controller=new AbortController()
 memberMoreController?.abort()
 memberMoreController=undefined
 loadingMoreMembers.value=false
 moreMembersError.value=false
 cleanup(()=>{
  controller.abort()
  memberMoreController?.abort()
  memberMoreController=undefined
  loadingMoreMembers.value=false
 })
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
  if(!controller.signal.aborted){cards.value=result.cards;members.value=result.ids;reading.value=result.reading;nextMemberPage.value=page+1}
 }catch{
  if(!controller.signal.aborted){
   cards.value=[]
   members.value=[]
   memberError.value='无法读取书单成员'
  }
 }finally{if(!controller.signal.aborted)membersLoading.value=false}
},{immediate:true})
const hasMoreMembers = computed(() => !!selected.value && nextMemberPage.value > 0 && memberOffset.value + members.value.length < selected.value.count)
async function loadMoreMembers() {
 const list=selected.value
 const pageToLoad=nextMemberPage.value
 if (!list || !hasMoreMembers.value || loadingMoreMembers.value || moreMembersError.value || !pageToLoad) return
 const controller=new AbortController()
 memberMoreController=controller
 loadingMoreMembers.value=true
 try {
  await waitForLibraryWrites()
  const response=await fetch('/api/readlists/'+list.id+'/members?page='+pageToLoad,{signal:controller.signal})
  if (!response.ok) throw Error()
  const result=await response.json() as {cards:Card[]; ids:string[]}
  if (controller.signal.aborted || memberMoreController !== controller || selected.value?.id !== list.id) return
  const seen=new Set(members.value)
  const additions=result.ids.filter(id=>{
   if (seen.has(id)) return false
   seen.add(id)
   return true
  })
  members.value=[...members.value,...additions]
  const cardsByID=new Map(cards.value.map(book=>[book.id,book]))
  for (const book of result.cards) cardsByID.set(book.id,book)
  cards.value=[...cardsByID.values()]
  nextMemberPage.value=result.ids.length ? pageToLoad+1 : 0
 } catch {
  if (!controller.signal.aborted && memberMoreController===controller) moreMembersError.value=true
 } finally {
  if (memberMoreController===controller) {
   memberMoreController=undefined
   loadingMoreMembers.value=false
  }
 }
}
function retryMoreMembers() {
 moreMembersError.value=false
 void loadMoreMembers()
}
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
watch(()=>route.params.id,()=>{
  busy.value=false
  panel.value=undefined
  lists.value=[]
  refresh()
},{immediate:true})
onBeforeUnmount(()=>pending?.abort())
watch(completedScan, () => { void refresh() })

function saved() {
  panel.value=undefined
  refresh()
}
function conflict(reason:string) {
  message.value=reason
  saved()
}

async function change(book:string,action:'up'|'down'|'remove'){
 const list=selected.value
 if(!list?.owned || busy.value)return
 busy.value=true
 try{
  const response=await fetch('/api/readlists/'+list.id+'/members',{
   method:'PATCH', headers:{'Content-Type':'application/json'},
   body:JSON.stringify({revision:list.revision,book,action})
  })
  if(!response.ok)throw Error((await response.text()).trim())
 }catch(e){
  message.value=e instanceof Error && e.message ? e.message : '更新书单失败'
 }finally{
  if (selected.value?.id===list.id) await refresh()
  if (Number(route.params.id)===list.id) busy.value=false
 }
}
</script>

<template>
<section class="wrap reading-lists" :class="{'shelf-ready':listReady}">
  <p v-if="loadState==='error'" role="alert">无法加载书单 <button @click="refresh">重试</button></p>
  <LoadingIndicator v-else-if="loadState==='loading'" label="正在加载书单"/>
  <template v-else-if="!route.params.id">
    <div class="index-heading">
      <h1>我的书单</h1>
      <div class="tools">
        <button title="从 ComicRack 书单文件导入" @click="panel='import'"><Upload :size="16"/>导入 CBL</button>
        <button v-if="isPublic || mine.length" class="primary" @click="panel='create'"><Plus :size="17"/>新建书单</button>
      </div>
    </div>
    <div class="sections">
      <RouterLink to="/shared-lists" :class="{active:!isPublic}">我创建的 <small>{{mine.length}}</small></RouterLink>
      <RouterLink to="/shared-lists?view=public" :class="{active:isPublic}">他人公开 <small>{{others.length}}</small></RouterLink>
    </div>
    <div v-if="shown.length" class="directory">
      <RouterLink v-for="list in shown" :key="list.id" :to="'/readlists/'+list.id" class="entry" :aria-label="list.name+' · '+list.count+' 本书'">
        <span class="stack">
          <img v-if="list.cover" v-nearby-cover="coverURL({id:list.cover,modified:String(list.revision)})" alt="">
          <ListOrdered v-else :size="32"/>
        </span>
        <div>
          <strong :title="list.name">{{list.name}}</strong>
          <small>{{list.count}} 本<span>·</span>
            <component :is="list.public?UsersRound:LockKeyhole" :size="13"/>{{list.public?'公开':'仅自己'}}
          </small>
        </div>
        <ChevronRight :size="17"/>
      </RouterLink>
    </div>
    <div v-else class="blank">
      <div class="books"><BookOpen :size="32" :stroke-width="1.7"/></div>
      <h2>{{isPublic?'还没有可阅读的公开书单':'创建你的第一份书单'}}</h2>
      <p>{{isPublic?'其他读者公开的书单会出现在这里。':'把喜欢的漫画放在一起，按自己的顺序阅读。'}}</p>
      <button v-if="!isPublic" class="primary" @click="panel='create'"><Plus :size="17"/>新建书单</button>
    </div>
    <AdminDialog v-if="panel==='import'" title="导入 CBL" :busy="importer?.busy" @dismiss="panel=undefined">
      <div class="import">
        <p>选择 .cbl 文件，核对匹配的漫画后，创建一份仅自己可见的书单。</p>
        <ReadListImport ref="importer" @created="id=>router.push('/readlists/'+id)"/>
      </div>
    </AdminDialog>
    <ReadListDialog v-if="panel==='create'" @dismiss="panel=undefined" @saved="id=>router.push('/readlists/'+id)"/>
  </template>
  <template v-else-if="selected">
    <RouterLink :to="back" class="back"><ArrowLeft :size="16"/>我的书单</RouterLink>
    <div class="list-title">
      <h1>{{selected.name}}</h1>
      <small><component :is="selected.public?UsersRound:LockKeyhole" :size="14"/>{{selected.public?'公开':'仅自己'}} · {{selected.count}} 本</small>
      <button v-if="selected.owned" class="tool" title="书单设置" aria-label="书单设置" :disabled="busy" @click="panel='edit'"><Settings2 :size="18"/></button>
    </div>
    <div class="tools detail-tools" v-if="selected.count">
      <RouterLink v-if="reading?.bookId" class="primary" :to="readerLink(reading.bookId)">
        <BookOpen :size="16"/>{{reading.page?'继续阅读':'开始阅读'}}
      </RouterLink>
      <button v-if="selected.owned" :disabled="busy" @click="panel='pick'"><BookPlus :size="16"/>添加漫画</button>
      <RouterLink class="tool" aria-label="在书架浏览" title="在书架浏览" :to="{path:'/library',query:{readList:String(selected.id)}}"><Library :size="17"/><span>在书架浏览</span></RouterLink>
      <a class="tool" aria-label="导出 CBL" title="导出 CBL" :href="'/api/readlists/'+selected.id+'/cbl'" download><Download :size="17"/><span>导出 CBL</span></a>
      <CatalogPagination :page="memberPage" :pages="memberPages" label="书单分页"/>
    </div>
    <p v-if="memberError" role="alert">{{memberError}} <button @click="retryMembers++">重试</button></p>
    <LoadingIndicator v-else-if="membersLoading && !members.length" label="正在加载书单成员"/>
    <div v-else-if="!selected.count" class="blank">
      <div class="books"><ListOrdered :size="32"/></div>
      <h2>书单里还没有漫画</h2>
      <p>在这里一次选多本，也可以从漫画详情页加入。</p>
      <button v-if="selected.owned" class="primary" @click="panel='pick'"><Plus :size="17"/>添加漫画</button>
    </div>
    <ol v-else ref="memberList" :start="memberOffset+1" class="lists">
      <li v-for="(id,i) in members" :key="id">
        <span class="number">{{memberOffset+i+1}}</span>
        <RouterLink v-if="byID.has(id)" class="member" :to="readerLink(id)" @click.capture="rememberKeyboardLink" :aria-label="byID.get(id)!.title">
          <img v-nearby-cover="coverURL(byID.get(id)!)" alt="" width="52" height="74">
          <div><strong>{{byID.get(id)!.title}}</strong>
            <small>{{memberSubtitles.get(byID.get(id)!)}}</small>
          </div>
        </RouterLink>
        <span v-else class="member">书籍已移出书库</span>
        <div class="member-controls" v-if="selected.owned">
          <button title="上移" aria-label="上移" :disabled="busy||membersLoading||memberOffset+i===0" @click="change(id,'up')"><ArrowUp :size="16"/></button>
          <button title="下移" aria-label="下移" :disabled="busy||membersLoading||memberOffset+i===selected.count-1" @click="change(id,'down')"><ArrowDown :size="16"/></button>
          <button class="remove" title="移出书单" aria-label="移出书单" :disabled="busy||membersLoading" @click="change(id,'remove')"><Trash2 :size="16"/></button>
        </div>
      </li>
    </ol>
    <ViewportPager v-if="hasMoreMembers" :has-more="hasMoreMembers" :loading="loadingMoreMembers" :generation="members.length" @load="loadMoreMembers"/>
    <LoadingIndicator v-if="loadingMoreMembers" inline label="正在加载书单成员"/>
    <p v-if="moreMembersError" class="pager-error" role="alert">无法加载更多书单成员 <button @click="retryMoreMembers">重试</button></p>
    <ReadListDialog v-if="panel==='edit' && selected.owned" :list="selected" @dismiss="panel=undefined" @saved="saved" @conflict="refresh" @deleted="router.replace('/shared-lists')"/>
    <CollectionEditor v-if="panel==='pick' && selected.owned" :draft="selected" @dismiss="panel=undefined" @saved="saved" @conflict="conflict"/>
  </template>
  <p v-else class="empty-state">书单不存在或已不再公开。<RouterLink to="/shared-lists">返回我的书单</RouterLink></p>
</section>
</template>

<style scoped>
.reading-lists {overflow-wrap:anywhere}
.index-heading,.tools,.list-title,.sections,.sections a,.entry,.back,.tool,.lists li,.member,.member-controls,small {display:flex; align-items:center; gap:8px}
.index-heading,.tools,.list-title {flex-wrap:wrap}
.index-heading {justify-content:space-between; gap:12px}
h1,h2,p {margin:0}
h1 {font-size:23px; line-height:1.4}
.tools,.tool,.back {font-size:14px}
.sections {gap:26px; margin:16px 0 22px; border-bottom:1px solid var(--border-subtle)}
.sections a {padding:8px 2px 12px; color:var(--text-secondary); border-bottom:2px solid transparent; margin-bottom:-1px; font-weight:500}
.sections small {border-radius:6px; background:var(--bg-hover); padding:0 6px; color:inherit}
.sections .active,.sections a:hover {color:var(--accent-hover)}
.sections .active {border-color:var(--brand); font-weight:600}
.active small {background:var(--accent-soft)}
.directory {display:grid; grid-template-columns:repeat(auto-fill,minmax(min(100%,295px),1fr)); gap:16px}
.entry,.lists {background:var(--bg-surface); border:1px solid var(--border-subtle); border-radius:var(--radius-lg)}
.entry {padding:16px; gap:18px; transition:border-color .2s,box-shadow .2s}
.entry:hover {border-color:var(--brand); box-shadow:0 4px 18px var(--panel-shadow)}
.entry>div,.member>div {min-width:0; flex:1}
.entry>svg,.number {color:var(--text-muted)}
.stack,.books {position:relative; isolation:isolate; display:grid; place-items:center; width:72px; height:100px; flex:none;
  border-radius:7px; color:var(--accent-hover); background:var(--accent-soft); margin-right:6px; box-shadow:0 2px 6px var(--panel-shadow)}
.stack img {width:100%; height:100%; position:absolute; object-fit:cover; border-radius:inherit}
.stack:before,.stack:after,.books:before,.books:after {content:""; position:absolute; inset:0; z-index:-1; border-radius:inherit}
.stack:before {background:var(--border-strong); inset:8px -8px 8px 100%; border-radius:0 4px 4px 0}
.stack:after {background:var(--bg-hover); inset:4px -4px 4px 100%; border-radius:0 4px 4px 0}
strong {display:-webkit-box; -webkit-line-clamp:2; -webkit-box-orient:vertical; overflow:hidden; color:var(--text-primary); font-weight:600}
small {color:var(--text-secondary); font-size:13px; gap:5px}
.entry small {margin-top:10px}
.entry small span {margin:0 3px}
.blank {text-align:center; padding:clamp(45px,10vh,108px) 8px}
.books {margin:0 auto 26px; color:#774000; background:none; width:65px; height:84px; box-shadow:0 8px 24px #e5941a26}
.books:before,.books:after {z-index:-2; background:#e399342b; border:1px solid #e3993430; transform:rotate(-18deg) translateX(-20px)}
.books:after {transform:rotate(18deg) translateX(20px)}
.books svg {z-index:1; border-radius:inherit; width:100%; height:100%; padding:16px; background:linear-gradient(135deg,#ffdc89,#ffb342)}
h2 {font-size:19px}
p {color:var(--text-secondary); font-size:14px; margin:8px auto 20px; line-height:1.8}
.blank p {max-width:340px}
.import {padding:0 18px 20px}
.back {width:fit-content; color:var(--text-secondary); margin-bottom:14px}
.list-title {margin-bottom:16px; gap:12px}
.list-title small {white-space:nowrap}
.tool,.member-controls button {color:var(--text-secondary); background:transparent; padding:8px; border:0; border-radius:var(--radius-sm)}
.tool:hover,.member:hover strong,.back:hover {color:var(--accent-hover)}
.detail-tools {margin-bottom:18px}
.detail-tools .catalog-pagination {margin-left:auto}
.lists {margin:0; padding:0; list-style:none}
.lists li {padding:10px 14px; gap:14px}
.lists li + li {border-top:1px solid var(--border-subtle)}
.number {text-align:center; min-width:2ch; font-size:14px; font-variant-numeric:tabular-nums}
.member {min-width:0; flex:1; gap:16px}
.member img {border-radius:5px; object-fit:cover; background:var(--bg-input)}
.member small {display:block; overflow:hidden; text-overflow:ellipsis; white-space:nowrap; margin-top:4px}
.member-controls {gap:3px}
.member-controls button {width:36px; height:36px}
.member-controls button:disabled {opacity:.3}
.remove:hover {color:var(--danger)}
@media (max-width:620px){
 .list-title {gap:6px}
 .list-title h1 {flex:1 1 auto; font-size:20px}
 .detail-tools .tool span {display:none}
 .detail-tools .tool {justify-content:center; min-width:36px; height:36px}
 .index-heading h1 {font-size:21px}
 .tools {gap:5px}
 .tools button,.tools a {padding:8px; font-size:13px}
 .entry {padding:13px}
 .lists li {gap:8px; padding:10px 8px; position:relative}
 .member {gap:10px}
 .member strong {font-size:14px}
 .member img {width:46px; height:66px}
 .lists li:has(.member-controls) .member>div {padding-bottom:32px}
 .member small {margin-top:1px; font-size:12px}
 .member {align-items:flex-start}
 .member img {align-self:center; flex:none}
 .member-controls {position:absolute; right:6px; bottom:6px}
 .member-controls button {height:32px}
 .number {font-size:12px}
}
</style>
