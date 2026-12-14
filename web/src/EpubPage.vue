<script setup lang="ts">
import LoadingIndicator from './LoadingIndicator.vue'
import {computed,onMounted,onUnmounted,ref,watch} from 'vue'
const props=defineProps<{src:string; page:number; inset:number; bottomInset:number; target?:{fragment:string;block?:number}}>()
const emit=defineEmits<{load:[block?:number];error:[];jump:[page:number,fragment:string]}>()
interface LinkTarget {page?:number; fragment?:string}
interface TextRun extends LinkTarget { link?:number; text?:string; break?:boolean; bold?:boolean; italic?:boolean}
interface Block extends LinkTarget {runs?:TextRun[]; kind:string; text?:string; image?:string; anchors?:string[]}
const blocks=ref<Block[]>()
const imageOnly = computed(() => blocks.value?.length === 1 && !!blocks.value[0].image)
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
function isLink(run: LinkTarget) {
  return !!run.page || (!!run.fragment && anchorBlocks.value.has(run.fragment))
}
function groupRuns(runs: TextRun[]) {
  const groups: TextRun[][] = []
  for (const run of runs) {
    const last = groups[groups.length - 1]
    if (run.link && last?.[0].link === run.link) last.push(run)
    else groups.push([run])
  }
  return groups
}
function followLink(run: LinkTarget) {
  if (run.page) emit('jump', run.page, run.fragment ?? '')
  else if (run.fragment && anchorBlocks.value.has(run.fragment)) emit('jump', props.page, run.fragment)
}
watch([chapterElement,()=>props.target],([chapter,target])=>{
  if(!chapter)return
  const index=target?.block ?? anchorBlocks.value.get(target?.fragment ?? '') ?? 0
  const block=chapter.children[index] ? index : 0
  if (target) {
    const destination = (chapter.children[block] || chapter) as HTMLElement
    if (target.fragment && anchorBlocks.value.has(target.fragment)) destination.focus({preventScroll:true})
    destination.scrollIntoView({block:'start'})
  }
  if(!imageOnly.value)emit('load',block)
},{flush:'post'})
function visibleBlock(){
  const chapter=chapterElement.value
  if(!chapter || !chapter.children.length || imageOnly.value)return
  const elements=chapter.children
  let low=0
  let high=elements.length-1
  const top=(chapter.parentElement?.getBoundingClientRect().top ?? 0)+props.inset+1
  while(low<high){
    const middle=Math.floor((low+high+1)/2)
    if(elements[middle].getBoundingClientRect().top<=top)low=middle
    else high=middle-1
  }
  return low
}
defineExpose({visibleBlock})
const request=new AbortController()
const failedImages=ref(new Set<number>())
const loadingChapter=ref(false)
const failedRetryIndex = ref<number>()
const slowChapter = ref(false)
watch(loadingChapter, (loading, _, cleanup) => {
  slowChapter.value = false
  if (!loading || blocks.value) return
  const timer = window.setTimeout(() => { slowChapter.value = true }, 400)
  cleanup(() => window.clearTimeout(timer))
})
function imageFailed(index:number) {
  if(imageOnly.value) emit('error')
  else failedImages.value.add(index)
}
async function loadChapter(retryIndex?: number){
  if(loadingChapter.value)return
  loadingChapter.value=true
  failedRetryIndex.value = undefined
  try {
    const response=await fetch(props.src,{signal:request.signal,cache:failedImages.value.size ? 'reload' : 'default'})
    if(!response.ok) throw Error()
    const mediaType = response.headers.get('Content-Type')?.split(';', 1)[0].trim().toLowerCase()
    if (mediaType === 'application/json') {
      const chapter=await response.json()
      if(request.signal.aborted)return
      blocks.value=chapter
      failedImages.value.clear()
    } else {
      const blob=await response.blob()
      if(!request.signal.aborted)imageURL.value=URL.createObjectURL(blob)
    }
  } catch {
    if (request.signal.aborted) return
    if (blocks.value) failedRetryIndex.value = retryIndex
    else emit('error')
  }
  finally { loadingChapter.value=false }
}
onMounted(() => loadChapter())
onUnmounted(()=>{request.abort();if(imageURL.value)URL.revokeObjectURL(imageURL.value)})
</script>
<template>
  <img v-if="imageURL" :src="imageURL" :alt="'第 '+page+' 页'" @load="emit('load')" @error="emit('error')">
  <article ref="chapterElement" v-else-if="blocks" class="chapter" :class="{'image-chapter':imageOnly}" :aria-label="'第 '+page+' 章'">
    <template v-for="(block,i) in blocks" :key="i">
      <p v-if="block.kind==='missing-image'" tabindex="-1">
        <button v-if="isLink(block)" role="link" type="button" @click.stop="followLink(block)">{{block.text || '图片链接'}}（插图缺失）</button>
        <template v-else>{{block.text ? block.text+'（插图缺失）' : '插图缺失'}}</template>
      </p>
      <div v-else-if="failedImages.has(i)" class="image-retry" @click.stop>
        <button type="button" :disabled="loadingChapter" @click="loadChapter(i)">
          重新加载插图<span v-if="block.text">（{{block.text}}）</span>
        </button>
        <span v-if="failedRetryIndex === i" role="alert">插图重试失败</span>
      </div>
      <button v-else-if="block.image && isLink(block)" class="image-link" role="link" type="button" @click.stop="followLink(block)">
        <img :src="block.image" @load="imageOnly && emit('load')" @error="imageFailed(i)" :alt="block.text || '图片链接'">
      </button>
      <img tabindex="-1" v-else-if="block.image" :src="block.image" @load="imageOnly && emit('load')" @error="imageFailed(i)" :alt="block.text || ''">
      <component v-else :is="/^h[1-6]$/.test(block.kind)?block.kind:'p'" tabindex="-1">
        <template v-if="block.runs">
          <component v-for="(group,j) in groupRuns(block.runs)" :key="j"
            :is="isLink(group[0]) ? 'button' : 'span'"
            :role="isLink(group[0]) ? 'link' : undefined" :type="isLink(group[0]) ? 'button' : undefined"
            v-on="isLink(group[0]) ? {click:(e:MouseEvent) => { e.stopPropagation(); followLink(group[0]) }} : {}">
            <template v-for="(run,k) in group" :key="k">
              <br v-if="run.break">
              <span v-else :class="{bold:run.bold,italic:run.italic}">{{run.text}}</span>
            </template>
          </component>
        </template>
        <template v-else>{{block.text}}</template>
      </component>
    </template>
  </article>
  <LoadingIndicator v-else-if="slowChapter" immediate :label="'正在加载第 '+page+' 页'"/>
</template>
<style scoped>
.chapter{margin:auto;max-width:68ch;padding:clamp(20px,5vw,56px);text-align:start;color:inherit;line-height:1.7;font:1.18rem/1.7 Georgia,serif;overflow-wrap:anywhere}
.with-controls .chapter:not(.image-chapter) {
  padding-bottom: max(clamp(20px,5vw,56px), v-bind('props.bottomInset + "px"'));
  padding-top: max(clamp(20px,5vw,56px), v-bind('props.inset + "px"'));
}
.chapter button{display:inline;padding:0;background:none;color:inherit;font:inherit;text-decoration:underline}
.chapter .bold{font-weight:bold}.chapter .italic{font-style:italic}
.chapter>*{scroll-margin-top:v-bind('props.inset + "px"')}.chapter p{color:inherit}
article.chapter img{width:auto;height:auto;max-width:100%}
.image-retry [role="alert"] { display: block; }
.image-link{max-width:100%}
.image-chapter{padding:0;max-width:none;text-align:center}
.scale-screen .image-chapter,.scale-screen .image-chapter .image-link{height:100%;width:100%}
.scale-screen .image-chapter img{width:100%;height:100%;object-fit:contain}
.scale-width .image-chapter :is(img,.image-link){width:100%}
.scale-original .image-chapter :is(img,.image-link){max-width:none}
</style>
