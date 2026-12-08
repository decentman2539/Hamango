<script setup lang="ts">
import {onMounted,onUnmounted,ref} from 'vue'
const props=defineProps<{src:string; page:number}>()
const emit=defineEmits<{load:[];error:[]}>()
interface Block {kind:string; text?:string; image?:string}
const blocks=ref<Block[]>()
const imageURL=ref('')
const request=new AbortController()
onMounted(async()=>{
  try {
    const response=await fetch(props.src,{signal:request.signal})
    if(!response.ok) throw Error()
    if(response.headers.get('Content-Type')==='application/json'){
      const chapter=await response.json()
      if(request.signal.aborted)return
      blocks.value=chapter
      emit('load')
    } else {
      const blob=await response.blob()
      if(!request.signal.aborted)imageURL.value=URL.createObjectURL(blob)
    }
  } catch { if(!request.signal.aborted)emit('error') }
})
onUnmounted(()=>{request.abort();if(imageURL.value)URL.revokeObjectURL(imageURL.value)})
</script>
<template>
  <img v-if="imageURL" :src="imageURL" :alt="'第 '+page+' 页'" @load="emit('load')" @error="emit('error')">
  <article v-else-if="blocks" class="chapter" :aria-label="'第 '+page+' 章'">
    <template v-for="(block,i) in blocks" :key="i">
      <img v-if="block.image" :src="block.image" :alt="block.text || ''">
      <component v-else :is="/^h[1-6]$/.test(block.kind)?block.kind:'p'">{{block.text}}</component>
    </template>
  </article>
</template>
<style scoped>
.chapter{margin:auto;max-width:68ch;padding:clamp(20px,5vw,56px);text-align:start;color:#eee;line-height:1.7;font:1.18rem/1.7 Georgia,serif;overflow-wrap:anywhere}
.chapter p{color:inherit}
article.chapter img{width:auto;height:auto;max-width:100%}
</style>
