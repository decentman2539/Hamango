<script setup lang="ts">
import {ref,onUnmounted} from 'vue'
const props=defineProps<{id:string; page:number}>()
const emit=defineEmits<{jump:[number]}>()
const panel=ref<HTMLElement>()
const entries=ref<{title:string;page:number}[]>()
const failed=ref(false)
const controller=new AbortController()
let loading=false
async function load(){
  if(entries.value || loading || !panel.value?.matches(':popover-open'))return
  failed.value=false
  loading=true
  try{
    const response=await fetch('/api/books/'+props.id+'/contents',{signal:controller.signal})
    if(!response.ok)throw Error()
    entries.value=await response.json()
  }catch{if(!controller.signal.aborted)failed.value=true}
  finally{loading=false}
}
function jump(page:number){
  panel.value?.hidePopover()
  emit('jump',page)
}
onUnmounted(()=>controller.abort())
</script>
<template>
  <button popovertarget="epub-contents">目录</button>
  <section ref="panel" id="epub-contents" popover aria-label="章节目录" @toggle="load">
    <p v-if="failed">无法读取章节目录 <button @click="load">重试</button></p>
    <p v-else-if="!entries">正在读取目录…</p>
    <ol v-else><li v-for="(entry,index) in entries" :key="index">
      <button :aria-current="page===entry.page?'page':undefined" @click="jump(entry.page)">{{entry.title}}</button>
    </li></ol>
  </section>
</template>
<style scoped>
section{margin:0;inset:66px auto auto 8px;max-height:65dvh;width:min(320px,92vw);overflow:auto;color:#eee;background:#272727;border:1px solid #555;border-radius:4px}
ol{list-style:none;margin:0;padding:4px}
li button{width:100%;text-align:start;background:transparent;overflow-wrap:anywhere}
button[aria-current]{color:#ffc15c;background:#404040}
</style>
