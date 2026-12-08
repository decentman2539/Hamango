<script setup lang="ts">
import {routePage} from './pagination'
import {computed,nextTick,ref,watch} from 'vue'
import {useRoute,useRouter} from 'vue-router'
import {coverURL,libraries,seriesPath} from './library'
import {restoreShelfScroll} from './shelfScroll'
import {vNearbyCover} from './nearbyCover'
import {user} from './session'
import {loadSeriesPage,type SeriesCard} from './shelfPages'
const route=useRoute(), router=useRouter()
const items=ref<SeriesCard[]>([]), total=ref(0), loading=ref(true), failed=ref(false), retry=ref(0)
const library=computed(()=>String(route.params.library || ''))
const shelf=computed(()=>library.value ? '/library/'+library.value : '/library')
const page=computed(()=>routePage(route.query.page))
const query=computed(()=>String(route.query.q || ''))
const term=ref('')
watch([query, page, library], ([value]) => {
  term.value = value
}, {immediate: true})
function search(){router.push({query:{q:term.value.trim() || undefined}})}
watch([library,page,query,retry],async ([id,p,q],_,cleanup)=>{
  const controller=new AbortController()
  cleanup(()=>controller.abort())
  loading.value=true
  failed.value=false
  try {
    const params=new URLSearchParams({library:id,page:String(p),q})
    if (!user.value) return
    const data=await loadSeriesPage(user.value.id,params.toString(),controller.signal)
    if(controller.signal.aborted)return
    items.value=data.items
    total.value=data.total
    const last=Math.max(1,Math.ceil(data.total/24))
    if(p>last)await router.replace({query:{...route.query,page:String(last)}})
  } catch { if(!controller.signal.aborted)failed.value=true }
  finally {
    if(!controller.signal.aborted){
      loading.value=false
      await nextTick()
      if (!controller.signal.aborted && !failed.value) restoreShelfScroll(route.fullPath)
    }
  }
},{immediate:true})
</script>
<template>
<div class="wrap">
  <div class="row"><h1>{{libraries.find(l=>String(l.id)===library)?.name || '全部书库'}} · 系列</h1>
    <RouterLink :to="{path:shelf, query:{q:query || undefined}}">按卷册浏览</RouterLink></div>
  <form @submit.prevent="search"><label>系列名称 <input type="search" v-model="term"></label> <button>搜索系列</button></form>
  <p v-if="failed" role="alert">无法加载系列 <button @click="retry++">重试</button></p>
  <p v-else-if="loading">正在加载系列…</p>
  <template v-else>
    <p>{{total ? total+' 个系列' : '没有找到系列'}}</p>
    <div class="grid shelf-ready"><RouterLink class="card" v-for="s in items" :key="seriesPath(s)" :to="seriesPath(s)">
      <img v-nearby-cover="coverURL({id:s.coverId,modified:s.modified})" alt=""><strong class="card-title" :title="s.series">{{s.series}}</strong>
      <small>{{s.volumes}} 卷 <template v-if="!library">· {{libraries.find(l=>l.id===s.libraryId)?.name}}</template></small>
    </RouterLink></div>
    <nav v-if="total>24" aria-label="系列分页">
      <RouterLink v-if="page>1" :to="{query:{...route.query,page:String(page-1)}}">上一页</RouterLink>
      <span>第 {{page}} / {{Math.ceil(total/24)}} 页</span>
      <RouterLink v-if="page*24<total" :to="{query:{...route.query,page:String(page+1)}}">下一页</RouterLink>
    </nav>
  </template>
</div>
</template>

<style scoped>
.row h1 {
  min-width: 0;
  overflow-wrap: anywhere;
}
.row > a {
  flex-shrink: 0;
}
</style>
