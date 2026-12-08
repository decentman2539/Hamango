<script setup lang="ts">
import {computed, ref, watch} from 'vue'
import {useRoute} from 'vue-router'
import {coverURL, seriesPath} from './library'

interface Card {title:string; path:string; image?:string; subtitle?:string}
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
        row.cards.push({title:item.title,path:'/book/'+item.id,subtitle:item.series,image:coverURL(item)})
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
        <div v-if="row.cards.length" class="carousel">
          <RouterLink v-for="card in row.cards" :key="card.path" :to="card.path" class="card">
            <img v-if="card.image" :src="card.image" alt="" loading="lazy">
            <strong>{{card.title}}</strong><small v-if="card.subtitle">{{card.subtitle}}</small>
          </RouterLink>
        </div>
        <p v-if="row.loading" role="status">正在搜索…</p>
        <p v-else-if="row.failed" role="alert">搜索失败 <button @click="load(row)">重试</button></p>
        <button v-else-if="row.more" @click="load(row)">加载更多{{row.name}}</button>
      </section>
    </template>
  </article>
</template>
