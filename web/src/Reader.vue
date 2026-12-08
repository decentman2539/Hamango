<script setup lang="ts">
import {computed,ref,watch,onMounted,onUnmounted} from 'vue'
import {getReadLists,type ReadList} from './readlists'
import {useRoute} from 'vue-router'
import {books,pageURL,message} from './library'
const route=useRoute(),n=ref(1)
const book=computed(()=>books.value.find(b=>b.id===route.params.id))
const privateMode=computed(()=>route.query.incognito==='true')
const list=ref<ReadList>()
watch(()=>route.query.list,async (id,_,cleanup)=>{
 let active=true
 cleanup(()=>{active=false})
 list.value=undefined
 if(!id)return
 try{
  const found=(await getReadLists()).find(item=>item.id===Number(id))
  if(active)list.value=found
 }catch{if(active)message.value='无法加载阅读列表'}
},{immediate:true})
const nextBook=computed(()=>{
 const order=list.value?.books.filter(id=>books.value.some(b=>b.id===id))??[]
 const index=order.indexOf(String(route.params.id))
 return index>=0?order[index+1]:undefined
})
const ready=ref(false)
let pending=Promise.resolve()
watch([book,privateMode],async ([b,incognito],_,cleanup)=>{
 let active=true
 cleanup(()=>{active=false})
 ready.value=false
 if(!b)return
 try{
  await pending
  let page=1
  if(!incognito){
   const response=await fetch('/api/books/'+b.id+'/progress')
   if(!response.ok)throw Error()
   page=await response.json()
  }
  if(active){n.value=page;ready.value=true}
 }catch{if(active)message.value='无法读取阅读进度'}
},{immediate:true})
function move(delta:number){if(book.value)n.value=Math.min(book.value.pages,Math.max(1,n.value+delta))}
function record(){
 const b=book.value,page=n.value
 if(!b||privateMode.value||!ready.value)return
 pending=pending.then(async ()=>{
  const response=await fetch('/api/books/'+b.id+'/progress',{
   method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify(page)
  })
  if(!response.ok)throw Error()
 }).catch(()=>{message.value='阅读进度保存失败'})
}
function key(e:KeyboardEvent){if(e.key==='ArrowRight')move(1);if(e.key==='ArrowLeft')move(-1)}
onMounted(()=>window.addEventListener('keydown',key));onUnmounted(()=>window.removeEventListener('keydown',key))
</script>
<template><template v-if="book"><nav><RouterLink v-if="list" :to="'/readlists/'+list.id">← {{list.name}}</RouterLink><RouterLink v-else :to="'/book/'+book.id">← {{book.title}}</RouterLink><span v-if="privateMode">无痕阅读</span></nav>
<img v-if="ready" class="page" :key="n" :src="pageURL(book,n)" :alt="'第 '+n+' 页'" @load="record"><footer v-if="ready"><button @click="move(-1)" :disabled="n===1">上一页</button>{{n}} / {{book.pages}}<button @click="move(1)" :disabled="n===book.pages">下一页</button><RouterLink v-if="n===book.pages && nextBook" :to="{path:'/book/'+nextBook+'/read',query:route.query}">阅读下一本</RouterLink></footer></template><p v-else>书籍不存在</p></template>
