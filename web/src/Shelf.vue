<script setup lang="ts">
import {user} from "./session"
import {computed,ref,watch} from 'vue'
import {useRoute,useRouter} from 'vue-router'
import {books,libraries,coverURL,scan,scanning,message,type Book} from './library'
const route=useRoute()
const router=useRouter()
const current=computed(()=>libraries.value.find(lib=>lib.id===Number(route.params.library)))
const scoped=(b:Book)=>!route.params.library || b.libraryId===Number(route.params.library)
const panel=ref(false)
const candidates=computed(()=>Array.from(new Set(books.value.filter(scoped).flatMap(book=>book.tags))).sort())
const selected=computed(()=>[route.query.tag].flat().filter((tag):tag is string=>typeof tag==='string'))
const filtered=ref<Book[]>([])
watch(selected,async (tags,_,onCleanup)=>{
  filtered.value=[]
  if(!tags.length)return
  const controller=new AbortController()
  onCleanup(()=>controller.abort())
  try{
    const query=new URLSearchParams()
    tags.forEach(tag=>query.append('tag',tag))
    const response=await fetch('/api/books?'+query,{signal:controller.signal})
    if(!response.ok)throw Error()
    filtered.value=await response.json()
  }catch{if(!controller.signal.aborted)message.value='无法获取筛选结果'}
},{immediate:true})
function toggle(tag:string){
  const tags=selected.value.includes(tag)?selected.value.filter(t=>t!==tag):[...selected.value,tag]
  router.push({query:{...route.query,tag:tags}})
}
const results=computed(()=>(selected.value.length?filtered.value:books.value).filter(b=>scoped(b)&&(!route.params.series||route.params.series===b.series)&&
 (b.title+' '+b.series).toLowerCase().includes(String(route.query.q||'').toLowerCase())))
</script>
<template><div class="wrap"><div class="row"><h1>{{route.params.series || (route.query.q ? '搜索结果' : current?.name || '全部书库')}}</h1><div class="actions"><button @click="panel=!panel" :aria-expanded="panel">筛选{{selected.length ? " · "+selected.length : ""}}</button><button v-if="user?.admin" @click="scan" :disabled="scanning">扫描书库</button></div></div>
<fieldset v-if="panel"><legend>标签</legend><label v-for="tag in candidates" :key="tag"><input type="checkbox" :checked="selected.includes(tag)" @change="toggle(tag)">{{tag}}</label><span v-if="!candidates.length">尚无标签</span></fieldset>
<p>{{results.length}} 本书</p><div class="grid"><RouterLink class="card" v-for="b in results" :key="b.id" :to="'/book/'+b.id"><img :src="coverURL(b)" alt="" loading="lazy"><strong>{{b.title}}</strong><small>{{b.series}} · {{b.pages}} 页</small></RouterLink></div>
<p v-if="!results.length">没有找到书籍</p></div></template>
