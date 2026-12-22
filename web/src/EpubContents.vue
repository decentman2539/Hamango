<script setup lang="ts">
import LoadingIndicator from './LoadingIndicator.vue'
import {ref,onUnmounted,watch} from 'vue'
const props=defineProps<{src:string; page:number; fragment?:string}>()
const emit=defineEmits<{jump:[number,string]}>()
const panel=ref<HTMLElement>()
const entries=ref<{title:string;page:number;fragment?:string}[]>()
const failed=ref(false)
let pending: AbortController | undefined
async function load(){
  if(entries.value || pending || !panel.value?.matches(':popover-open'))return
  failed.value=false
  const controller=new AbortController()
  pending=controller
  try{
    const response=await fetch(props.src,{signal:controller.signal})
    if(!response.ok)throw Error()
    const items=await response.json()
    if(!controller.signal.aborted)entries.value=items
  }catch{if(!controller.signal.aborted)failed.value=true}
  finally{if(pending===controller)pending=undefined}
}
function jump(page:number,fragment=""){
  panel.value?.hidePopover()
  emit('jump',page,fragment)
}
watch(() => props.src, () => {
  pending?.abort()
  pending=undefined
  entries.value=undefined
  failed.value=false
  void load()
})
onUnmounted(()=>pending?.abort())
</script>
<template>
  <button popovertarget="epub-contents">目录</button>
  <section ref="panel" id="epub-contents" popover tabindex="-1" autofocus aria-label="章节目录" @keydown.stop @toggle="load">
    <p v-if="failed">无法读取章节目录 <button @click="load">重试</button></p>
    <LoadingIndicator v-else-if="!entries" inline label="正在读取目录"/>
    <ol v-else><li v-for="(entry,index) in entries" :key="index">
      <button :aria-current="page===entry.page && (fragment || '')===(entry.fragment || '')?'page':undefined" @click="jump(entry.page,entry.fragment)">{{entry.title}}</button>
    </li></ol>
  </section>
</template>
<style scoped>
section{margin:0;inset:var(--toolbar-inset) auto auto 8px;box-sizing:border-box;max-height:min(65dvh,calc(100dvh - var(--toolbar-inset) - 8px));width:min(320px,92vw);overflow:auto;color:var(--text-primary);background:var(--bg-surface);border:1px solid var(--border-strong);border-radius:var(--radius-md);box-shadow:var(--shadow-lg)}
ol{list-style:none;margin:0;padding:4px}
li button{width:100%;text-align:start;background:transparent;overflow-wrap:anywhere}
button[aria-current]{color:var(--accent);background:var(--accent-soft)}
</style>
