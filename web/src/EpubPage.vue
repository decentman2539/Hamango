<script setup lang="ts">
import {computed,onMounted,onUnmounted,ref,watch} from 'vue'
const props=defineProps<{src:string; page:number; target?:{fragment:string;block?:number}}>()
const emit=defineEmits<{load:[];error:[];jump:[page:number,fragment:string]}>()
interface TextRun {page?:number; fragment?:string; text?:string; break?:boolean; bold?:boolean; italic?:boolean}
interface Block {runs?:TextRun[]; kind:string; text?:string; image?:string; anchors?:string[]}
const blocks=ref<Block[]>()
const imageURL=ref('')
const chapterElement=ref<HTMLElement>()
const anchorBlocks = computed(() => {
  const indices = new Map<string, number>()
  blocks.value?.forEach((block, index) => {
    for (const anchor of block.anchors ?? []) {
      if (!indices.has(anchor)) indices.set(anchor, index)
    }
  })
  return indices
})
function followLink(run: TextRun) {
  if (run.page) emit('jump', run.page, run.fragment ?? '')
  else if (run.fragment) followAnchor(run.fragment)
}
function followAnchor(fragment: string) {
  const index = anchorBlocks.value.get(fragment)
  if (index === undefined) return
  const element = chapterElement.value?.children[index] as HTMLElement | undefined
  element?.focus({preventScroll:true})
  element?.scrollIntoView({block:'start'})
}
watch([chapterElement,()=>props.target],([chapter,target])=>{
  if(!chapter || !target)return
  const index=target.block ?? anchorBlocks.value.get(target.fragment) ?? -1
  const element=chapter.children[index] || chapter
  element.scrollIntoView({block:'start'})
},{flush:'post'})
function visibleBlock(){
  const chapter=chapterElement.value
  if(!chapter || !chapter.children.length)return
  const elements=chapter.children
  let low=0
  let high=elements.length-1
  const top=(chapter.parentElement?.getBoundingClientRect().top ?? 0)+73
  while(low<high){
    const middle=Math.floor((low+high+1)/2)
    if(elements[middle].getBoundingClientRect().top<=top)low=middle
    else high=middle-1
  }
  return low
}
defineExpose({visibleBlock})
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
  <article ref="chapterElement" v-else-if="blocks" class="chapter" :aria-label="'第 '+page+' 章'">
    <template v-for="(block,i) in blocks" :key="i">
      <img tabindex="-1" v-if="block.image" :src="block.image" :alt="block.text || ''">
      <component v-else :is="/^h[1-6]$/.test(block.kind)?block.kind:'p'" tabindex="-1">
        <template v-if="block.runs" v-for="(run,j) in block.runs" :key="j">
          <br v-if="run.break">
          <button v-else-if="run.page || (run.fragment && anchorBlocks.has(run.fragment))" type="button" role="link"
            :class="{bold:run.bold,italic:run.italic}" @click.stop="followLink(run)">{{run.text}}</button>
          <span v-else :class="{bold:run.bold,italic:run.italic}">{{run.text}}</span>
        </template>
        <template v-else>{{block.text}}</template>
      </component>
    </template>
  </article>
</template>
<style scoped>
.chapter{margin:auto;max-width:68ch;padding:clamp(20px,5vw,56px);text-align:start;color:inherit;line-height:1.7;font:1.18rem/1.7 Georgia,serif;overflow-wrap:anywhere}
.chapter button{display:inline;padding:0;background:none;color:inherit;font:inherit;text-decoration:underline}
.chapter .bold{font-weight:bold}.chapter .italic{font-style:italic}
.chapter>*{scroll-margin-top:72px}.chapter p{color:inherit}
article.chapter img{width:auto;height:auto;max-width:100%}
</style>
