<script setup lang="ts">
import {computed, onMounted, ref, watch} from 'vue'
import {useRoute, useRouter} from 'vue-router'
import {message,coverURL,type Book} from './library'
import {user} from './session'
import {getReadLists,saveReadList,type ReadList} from './readlists'

const route = useRoute()
const router = useRouter()
const lists = ref<ReadList[]>([])
const loaded = ref(false)
const busy = ref(false)
const newName = ref('')
const addition = ref('')
const selected = computed(() => lists.value.find(list => list.id === Number(route.params.id)))
type Card = Pick<Book,'id'|'title'|'series'|'modified'>
const search=ref(''), candidatePage=ref(1), memberPage=ref(1)
const total=ref(0), candidates=ref<Card[]>([]), cards=ref<Card[]>([])
const candidateError=ref(''), memberError=ref(''), retry=ref(0)
const byID=computed(()=>new Map(cards.value.map(book=>[book.id,book])))
const memberOffset=computed(()=>(memberPage.value-1)*24)
const members=computed(()=>selected.value?.books.slice(memberOffset.value,memberOffset.value+24)??[])
const memberPages=computed(()=>Math.max(1,Math.ceil((selected.value?.books.length??0)/24)))
const available=computed(()=>candidates.value.filter(b=>!selected.value?.books.includes(b.id)))
watch(memberPages,count=>{memberPage.value=Math.min(memberPage.value,count)})
watch(()=>route.params.id,()=>{search.value='';candidatePage.value=1;memberPage.value=1})
watch(search,()=>{candidatePage.value=1})
watch([members,retry],async ([ids],_,cleanup)=>{
 const controller=new AbortController()
 cleanup(()=>controller.abort())
 cards.value=[]
 memberError.value=''
 if(!ids.length)return
 const params=new URLSearchParams()
 ids.forEach(id=>params.append('id',id))
 try{
  const response=await fetch('/api/shelf/cards?'+params,{signal:controller.signal})
  if(!response.ok)throw Error()
  const result=await response.json()
  if(!controller.signal.aborted)cards.value=result
 }catch{if(!controller.signal.aborted)memberError.value='无法读取书单成员'}
},{immediate:true})
watch([()=>selected.value?.id,search,candidatePage,retry],async ([id,q,page],_,cleanup)=>{
 const controller=new AbortController()
 cleanup(()=>controller.abort())
 candidates.value=[];addition.value='';candidateError.value=''
 if(!id || !user.value?.admin)return
 try{
  const params=new URLSearchParams({q,page:String(page)})
  const response=await fetch('/api/shelf?'+params,{signal:controller.signal})
  if(!response.ok)throw Error()
  const result=await response.json()
  if(controller.signal.aborted)return
  candidates.value=result.items
  total.value=result.total
 }catch{if(!controller.signal.aborted)candidateError.value='无法搜索卷册'}
},{immediate:true})

async function refresh() {
  lists.value = await getReadLists()
  loaded.value = true
}
onMounted(async () => {
  try { await refresh() } catch { message.value = '无法加载阅读列表' }
})

async function save(list: ReadList) {
  busy.value = true
  try {
    const saved = await saveReadList(list)
    await refresh()
    newName.value = ''
    addition.value = ''
    await router.push('/readlists/'+saved.id)
  } catch(e) {
    message.value = e instanceof Error ? e.message : '无法保存阅读列表'
    await refresh()
  } finally { busy.value = false }
}

function create() {
  return save({id:0,revision:0,name:newName.value,books:[]})
}

function reorder(index:number, offset:number) {
  const list = selected.value
  if (!list) return
  const updated = [...list.books]
  const target = index + offset
  if (target < 0 || target >= updated.length) return
  ;[updated[index], updated[target]] = [updated[target], updated[index]]
  return save({...list,books:updated})
}
</script>

<template>
<div class="wrap">
  <template v-if="!route.params.id">
    <h1>阅读列表</h1>
    <form v-if="user?.admin" class="actions" @submit.prevent="create">
      <label>列表名称 <input v-model="newName" required></label>
      <button :disabled="busy || !newName.trim()">创建列表</button>
    </form>
    <ul class="lists"><li v-for="list in lists" :key="list.id">
      <RouterLink :to="'/readlists/'+list.id">{{list.name}} · {{list.books.length}} 本书</RouterLink>
    </li></ul>
    <p v-if="loaded && !lists.length">暂无阅读列表</p>
  </template>
  <template v-else-if="selected">
    <RouterLink to="/readlists">← 阅读列表</RouterLink>
    <h1>{{selected.name}}</h1>
    <form v-if="user?.admin" class="actions" @submit.prevent="save({...selected,books:[...selected.books,addition]})">
      <label>搜索卷册 <input type="search" v-model="search"></label>
      <label>卷册 <select v-model="addition" required><option value="" disabled>选择书籍</option>
        <option v-for="book in available" :key="book.id" :value="book.id">{{book.series}} · {{book.title}}</option>
      </select></label><button :disabled="busy || !addition">添加卷册</button>
      <template v-if="total>24"><button type="button" :disabled="candidatePage===1" @click="candidatePage--">上一页候选</button><span>{{candidatePage}} / {{Math.ceil(total/24)}}</span><button type="button" :disabled="candidatePage*24>=total" @click="candidatePage++">下一页候选</button></template>
    </form>
    <p v-if="candidateError || memberError">{{candidateError || memberError}} <button @click="retry++">重试</button></p>
    <ol :start="memberOffset+1" class="lists"><li v-for="(id,i) in members" :key="id">
      <div class="actions"><template v-if="byID.has(id)">
        <img :src="coverURL(byID.get(id)!)" alt="" width="48">
        <RouterLink :to="'/book/'+id+'/read?list='+selected.id">{{byID.get(id)?.title}}</RouterLink>
      </template><span v-else>书籍已移出书库</span>
      <template v-if="user?.admin">
        <button :disabled="busy || memberOffset+i===0" @click="reorder(memberOffset+i,-1)">上移</button>
        <button :disabled="busy || memberOffset+i===selected.books.length-1" @click="reorder(memberOffset+i,1)">下移</button>
        <button :disabled="busy" @click="save({...selected,books:selected.books.filter(book=>book!==id)})">移出</button>
      </template></div>
    </li></ol>
    <nav v-if="memberPages>1"><button :disabled="memberPage===1" @click="memberPage--">上一页成员</button><span>{{memberPage}} / {{memberPages}}</span><button :disabled="memberPage===memberPages" @click="memberPage++">下一页成员</button></nav>
    <p v-if="!selected.books.length">列表中暂无卷册</p>
  </template>
  <p v-else-if="loaded">阅读列表不存在</p>
</div>
</template>
