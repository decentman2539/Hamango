<script setup lang="ts">
import {computed, ref, watch} from 'vue'
import {useRoute} from 'vue-router'
import {coverURL, seriesPath} from './library'

import {setReadStatus} from './readStatus'
import AddToReadList from './AddToReadList.vue'
import {user} from './session'

interface Card {book?:{id:string;pages:number}; title:string; path:string; image?:string; subtitle?:string}
const groups=[
  {name:'系列',endpoint:'/api/series'},
  {name:'卷册',endpoint:'/api/shelf'},
  {name:'系列合集',endpoint:'/api/search/collections'},
  {name:'阅读列表',endpoint:'/api/search/readlists'}
]
interface Row {name:string; endpoint:string; cards:Card[]; page:number; more:boolean; loading:boolean; failed:boolean}
const rows=ref<Row[]>([])
const route=useRoute()
const query=computed(()=>String(route.query.q || '').trim())
let signal:AbortSignal

const selected=ref<string[]>([])
const saving=ref(false)
const notice=ref('')

async function markSelected(completed:boolean) {
  if(saving.value || !selected.value.length)return
  const request=signal
  const ids=new Set(selected.value)
  const books=rows.value.find(row=>row.endpoint==='/api/shelf')?.cards
    .flatMap(card=>card.book && ids.has(card.book.id) ? [card.book] : []) ?? []
  saving.value=true
  notice.value=''
  const failed:string[]=[]
  for(const book of books){
    try{await setReadStatus(book.id,book.pages,completed)}
    catch{failed.push(book.id)}
  }
  if(request.aborted)return
  selected.value=failed
  saving.value=false
  notice.value=failed.length
    ? `已保存 ${books.length-failed.length} 卷，剩余 ${failed.length} 卷可重试`
    : `已将 ${books.length} 卷标记为${completed?'已读':'未读'}`
}
async function load(row:Row) {
  if(row.loading)return
  const request=signal
  row.loading=true
  row.failed=false
  try{
    const params=new URLSearchParams({q:query.value,page:String(row.page)})
    const response=await fetch(row.endpoint+'?'+params,{signal:request})
    if(!response.ok)throw Error()
    const data=await response.json()
    if(request.aborted)return
    for(const item of data.items){
      if(row.endpoint==='/api/series'){
        row.cards.push({title:item.series,path:seriesPath(item),subtitle:item.volumes+' 卷',image:coverURL({id:item.coverId,modified:item.modified})})
      }else if(row.endpoint==='/api/shelf'){
        row.cards.push({book:{id:item.id,pages:item.pages},title:item.title,path:'/book/'+item.id,subtitle:item.series,image:coverURL(item)})
      }else{
        row.cards.push({title:item.name,path:row.endpoint.replace('/api/search','')+'/'+item.id})
      }
    }
    row.more=data.more ?? (row.page*24<data.total)
    row.page++
  }catch{if(!request.aborted)row.failed=true}
  finally{row.loading=false}
}
watch(query,(term,_,cleanup)=>{
  const controller=new AbortController()
  cleanup(()=>controller.abort())
  signal=controller.signal
  selected.value=[]
  saving.value=false
  notice.value=''
  rows.value=groups.map(group=>({...group,cards:[],page:1,more:false,loading:false,failed:false}))
  if(term)rows.value.forEach(load)
},{immediate:true})
</script>

<template>
  <article class="wrap">
    <h1>搜索结果<span v-if="query"> · {{query}}</span></h1>
    <p v-if="!query">请输入搜索词</p>
    <p v-else-if="rows.every(row=>!row.loading && !row.failed && !row.cards.length)">没有找到匹配结果</p>
    <template v-for="row in rows" :key="row.endpoint">
      <section v-if="row.cards.length || row.failed || row.loading" :aria-label="row.name" class="home-section">
        <h2>{{row.name}}</h2>
        <template v-if="row.endpoint==='/api/shelf'">
          <div v-if="selected.length" class="actions">
            <span>已选择 {{selected.length}} 卷</span>
            <button :disabled="saving" @click="markSelected(true)">标记已读</button>
            <button :disabled="saving" @click="markSelected(false)">标记未读</button>
            <AddToReadList v-if="user?.admin" :books="selected" :disabled="saving" @saved="notice=$event;selected=[]"/>
            <button :disabled="saving" @click="selected=[]">取消选择</button>
          </div>
          <p v-if="notice" role="status">{{notice}}</p>
        </template>
        <div v-if="row.cards.length" class="carousel">
          <div v-for="card in row.cards" :key="card.path" class="card search-card">
            <input v-if="card.book" type="checkbox" v-model="selected" :value="card.book.id"
              :disabled="saving" :aria-label="'选择 '+card.title">
            <RouterLink :to="card.path">
            <img v-if="card.image" :src="card.image" alt="" loading="lazy">
            <strong>{{card.title}}</strong><small v-if="card.subtitle">{{card.subtitle}}</small>
          </RouterLink>
          </div>
        </div>
        <p v-if="row.loading" role="status">正在搜索…</p>
        <p v-else-if="row.failed" role="alert">搜索失败 <button @click="load(row)">重试</button></p>
        <button v-else-if="row.more" @click="load(row)">加载更多{{row.name}}</button>
      </section>
    </template>
  </article>
</template>

<style scoped>
.search-card { position:relative }
.search-card a { display:grid; gap:6px }
.search-card input { position:absolute; top:4px; left:4px; width:22px; height:22px; margin:0; accent-color:#efad37 }
</style>
