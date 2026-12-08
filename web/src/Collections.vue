<script setup lang="ts">
import {computed,onMounted,ref} from 'vue'
import {useRoute,useRouter} from 'vue-router'
import {books,libraries,seriesPath,message} from './library'
import {user} from './session'

interface Series { libraryId:number; series:string }
interface Collection { id:number; revision:number; name:string; series:Series[] }
const route=useRoute(), router=useRouter()
const rows=ref<Collection[]>([]), loaded=ref(false), busy=ref(false)
const draft=ref<Collection>(), selected=ref<string[]>([])
const current=computed(()=>rows.value.find(c=>c.id===Number(route.params.id)))
const candidates=computed(()=>new Map(books.value.map(b=>[seriesPath(b),b])))
const label=(s:Series)=>s.series+' · '+(libraries.value.find(l=>l.id===s.libraryId)?.name??'已移出的书库')

async function refresh(){
 const response=await fetch('/api/collections')
 if(!response.ok)throw Error('无法读取系列合集')
 rows.value=await response.json()
 loaded.value=true
}
onMounted(()=>refresh().catch(e=>message.value=e.message))
function edit(c:Collection={id:0,revision:0,name:'',series:[]}){
 draft.value={...c}
 selected.value=c.series.map(seriesPath)
}
async function submit(remove=false){
 const c=draft.value
 if(!c||busy.value)return
 busy.value=true
 try{
  const series=selected.value.flatMap(key=>{
   const b=candidates.value.get(key)
   return b?[{libraryId:b.libraryId,series:b.series}]:[]
  })
  const response=remove
   ?await fetch('/api/collections/'+c.id+'?revision='+c.revision,{method:'DELETE'})
   :await fetch('/api/collections',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({...c,series})})
  if(!response.ok){
   if(response.status===409){await refresh();draft.value=undefined}
   throw Error((await response.text()).trim())
  }
  const path=remove?'/collections':'/collections/'+(await response.json()).id
  await refresh()
  draft.value=undefined
  await router.push(path)
 }catch(e){message.value=e instanceof Error?e.message:'无法保存合集'}
 finally{busy.value=false}
}
</script>
<template><div class="wrap">
 <template v-if="draft && user?.admin">
  <h1>{{draft.id?'编辑合集':'创建合集'}}</h1>
  <form @submit.prevent="submit()"><label>合集名称 <input required v-model.trim="draft.name"></label>
   <fieldset><legend>系列</legend><label v-for="[key,b] in candidates" :key="key"><input type="checkbox" :value="key" v-model="selected">{{label(b)}}</label></fieldset>
   <button :disabled="busy">保存合集</button> <button type="button" :disabled="busy" @click="draft=undefined">取消</button>
   <button v-if="draft.id" type="button" :disabled="busy" @click="submit(true)">删除合集</button>
  </form>
 </template>
 <p v-else-if="!loaded">正在加载合集…</p>
 <template v-else-if="!route.params.id"><div class="row"><h1>系列合集</h1><button v-if="user?.admin" @click="edit()">创建合集</button></div>
 <p v-if="!rows.length">暂无合集</p><p v-for="c in rows" :key="c.id"><RouterLink :to="'/collections/'+c.id">{{c.name}} · {{c.series.length}} 个系列</RouterLink></p></template>
 <template v-else><RouterLink to="/collections">← 系列合集</RouterLink><template v-if="current"><div class="row"><h1>{{current.name}}</h1><button v-if="user?.admin" @click="edit(current)">编辑合集</button></div>
 <p v-if="!current.series.length">暂无系列</p><p v-for="s in current.series" :key="seriesPath(s)"><RouterLink :to="seriesPath(s)">{{label(s)}}</RouterLink></p></template><p v-else>找不到合集</p></template>
</div></template>
