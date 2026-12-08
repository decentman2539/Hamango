<script setup lang="ts">
import {computed,onMounted,ref} from 'vue'
import {books,coverURL,seriesPath,type Book} from './library'

const props=defineProps<{historyOnly?:boolean}>()
interface HistoryEntry {bookId:string;page:number;readAt:number}
const entries=ref<HistoryEntry[]>([])
const error=ref('')
const loading=ref(true)
async function refresh(){
  error.value=''
  loading.value=true
  try {
    const response=await fetch('/api/me/history')
    if(!response.ok) throw Error()
    entries.value=await response.json()
  } catch {error.value='无法读取阅读记录'} finally {loading.value=false}
}
onMounted(refresh)
const history=computed(()=>{
  const lookup=new Map(books.value.map(b=>[b.id,b]))
  return entries.value.flatMap(entry=>{
    const book=lookup.get(entry.bookId)
    return book?[{...entry,book}]:[]
  })
})
const newest=computed(()=>[...books.value].sort((a,b)=>b.added-a.added||a.title.localeCompare(b.title)))
const series=computed(()=>{
  const groups=new Map<string,Book>()
  for(const book of newest.value)groups.set(seriesPath(book),book)
  return [...groups.values()].sort((a,b)=>b.added-a.added||a.series.localeCompare(b.series))
})
const sections=computed(()=>[
  {name:'继续阅读',items:history.value.filter(e=>e.page<e.book.pages).slice(0,12).map(e=>({book:e.book,title:e.book.title,link:'/book/'+e.book.id+'/read',note:'第 '+e.page+' 页 / '+e.book.pages+' 页'}))},
  {name:'最近添加的书籍',items:newest.value.slice(0,12).map(b=>({book:b,title:b.title,link:'/book/'+b.id,note:b.series}))},
  {name:'最近添加的系列',items:series.value.slice(0,12).map(b=>({book:b,title:b.series,link:seriesPath(b),note:''}))},
  {name:'最近阅读的书籍',items:history.value.slice(0,12).map(e=>({book:e.book,title:e.book.title,link:'/book/'+e.book.id,note:e.page===e.book.pages?'已读完':'第 '+e.page+' 页'}))}
])
</script>
<template>
<div class="wrap">
  <div class="row"><h1>{{props.historyOnly?'历史记录':'主页'}}</h1><RouterLink to="/library">我的书库 →</RouterLink></div>
  <p v-if="error" role="alert">{{error}} <button @click="refresh">重试</button></p>
  <template v-if="historyOnly">
    <p v-if="!loading && !error && !history.length">暂无阅读记录</p>
    <ol class="history"><li v-for="entry in history" :key="entry.bookId">
      <RouterLink :to="'/book/'+entry.bookId+'/read'"><img :src="coverURL(entry.book)" alt=""><span><strong>{{entry.book.title}}</strong><small>{{entry.page===entry.book.pages?'已读完':'第 '+entry.page+' 页'}} · {{entry.book.pages}} 页</small></span></RouterLink>
      <time v-if="entry.readAt">{{new Date(entry.readAt).toLocaleString()}}</time>
    </li></ol>
  </template>
  <template v-else><section v-for="section in sections" :key="section.name" class="home-section">
    <h2>{{section.name}}</h2>
    <div class="carousel"><RouterLink v-for="item in section.items" :key="item.link" :to="item.link" class="card">
      <img :src="coverURL(item.book)" alt="" loading="lazy"><strong>{{item.title}}</strong><small>{{item.note}}</small>
    </RouterLink></div>
    <p v-if="!section.items.length && !loading && !error">暂无书籍</p>
  </section></template>
</div>
</template>
