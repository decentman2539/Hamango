<script setup lang="ts">
import {computed, ref, watch} from 'vue'
import {vCancelImage} from './cancelImage'

type Timeline = {offset:number; max:number; screen:number; pageAt:(offset:number)=>number; seek:(offset:number)=>void}
const props = defineProps<{page:number; count:number; dir:'ltr'|'rtl'; url?:(page:number)=>string; webtoon:boolean; estimated?:boolean; timeline?:Timeline}>()
const emit = defineEmits<{jump:[number]}>()
const input = ref<HTMLInputElement>()
const target = ref<number>()
const thumbnail = ref('')
let pointer:number|undefined
let lastX = 0
const fine = ref(false)
const scrubbing = computed(()=>target.value!==undefined)
defineExpose({input, scrubbing, focus:() => input.value?.focus({preventScroll:true})})

const value = computed(()=>target.value ?? props.timeline?.offset ?? props.page)
const previewPage = computed(()=>target.value===undefined ? undefined : props.timeline?.pageAt(target.value) ?? target.value)
const fraction = computed(() => {
  const ratio = props.timeline ? value.value / Math.max(1,props.timeline.max) : (value.value-1) / Math.max(1,props.count-1)
  return props.dir==='rtl' ? 1-ratio : ratio
})
const percent = computed(()=> (props.estimated && fraction.value>0 && fraction.value<1 ? '约 ' : '')+
  (fraction.value*100).toFixed(2)+'%')
// Scrubbing never changes the reader's page or its prefetch targets.
let lastPreview=0
watch(previewPage, (page,_,cleanup) => {
  if (!page || !props.url) {
    thumbnail.value=''
    return
  }
  // Bound thumbnail traffic even on long books with hundreds of slider steps.
  const src=props.url(page)
  const timer=window.setTimeout(()=>{
    lastPreview=performance.now()
    thumbnail.value=src
  },Math.max(0,100-(performance.now()-lastPreview)))
  cleanup(()=>window.clearTimeout(timer))
})
function start(e:PointerEvent) {
  if (!e.isPrimary || e.button!==0 || pointer!==undefined) return
  const slider = input.value!
  pointer=e.pointerId
  slider.focus({preventScroll:true})
  slider.setPointerCapture(pointer)
  lastX = e.clientX
  if (props.timeline) {
    const {left,width} = slider.getBoundingClientRect()
    // Grabbing a wide thumb on a thousand-page strip must not itself seek.
    if (Math.abs(lastX-left-8-fraction.value*(width-16))<=8) target.value=props.timeline.offset
  }
  move(e)
}
function move(e:PointerEvent) {
  if (e.pointerId!==pointer) return
  const {left,width,top} = input.value!.getBoundingClientRect()
  const span = Math.max(1,width-16)
  const ratio = Math.max(0,Math.min(1,(e.clientX-left-8)/span))
  const strip=props.timeline
  if (strip) {
    fine.value = e.clientY < top-36
    const speed = strip.max/span
    const delta = (e.clientX-lastX)*(fine.value ? Math.min(speed/10,strip.screen/24) : speed)
    const edge = !fine.value && (ratio===0 || ratio===1)
    const offset = target.value===undefined || edge ? ratio*strip.max : target.value+delta
    target.value = Math.max(0,Math.min(strip.max,offset))
    lastX=e.clientX
    return
  }
  target.value = 1+Math.round((props.dir==='rtl' ? 1-ratio : ratio)*(props.count-1))
}
function cancel() {
  if (pointer!==undefined && input.value?.hasPointerCapture(pointer)) input.value.releasePointerCapture(pointer)
  pointer=undefined
  target.value=undefined
  fine.value=false
}
function finish(e:PointerEvent) {
  if (pointer!==e.pointerId) return
  move(e)
  const destination=target.value!
  cancel()
  commit(destination)
}
function commit(destination:number) {
  if (props.timeline) props.timeline.seek(destination)
  else if (destination!==props.page) emit('jump',destination)
}
function key(e:KeyboardEvent) {
  if (pointer===undefined) {
    const strip=props.timeline
    if (!strip) return
    const steps:Record<string,number>={ArrowLeft:-.25,ArrowDown:-.25,ArrowRight:.25,ArrowUp:.25,PageUp:1,PageDown:-1}
    if (e.key in steps) {
      e.preventDefault()
      strip.seek(strip.offset+steps[e.key]*strip.screen)
    }
    return
  }
  e.preventDefault()
  e.stopPropagation()
  if (e.key==='Escape') cancel()
}
watch([()=>props.count,()=>props.dir,()=>props.timeline],cancel)
</script>

<template>
  <div class="track">
    <input ref="input" :aria-label="timeline?'阅读进度':'页码'" type="range" :min="timeline?0:1"
      :max="timeline?Math.max(1,timeline.max):count" :value="value" :dir="dir"
      :aria-valuetext="timeline ? percent+'，第 '+(previewPage ?? page)+' 页' : undefined"
      @input="pointer===undefined && commit(($event.target as HTMLInputElement).valueAsNumber)"
      @pointerdown.prevent="start" @pointermove="move" @pointerup="finish"
      @pointercancel="cancel" @lostpointercapture="cancel" @blur="cancel" @keydown="key">
    <div v-if="previewPage" class="scrub-preview" :class="{webtoon}" :style="{'--fraction':fraction}">
      <div v-if="url" class="image">
        <img v-if="thumbnail" :key="thumbnail" v-cancel-image :src="thumbnail" alt="" @error="thumbnail=''">
      </div>
      <span>第 {{previewPage}} 页<template v-if="timeline"> · {{percent}}</template></span>
      <small v-if="timeline">{{fine?'细调中':'上移可细调'}}</small>
    </div>
  </div>
</template>

<style scoped>
.track {position:relative;flex:1;min-width:40px;max-width:720px;margin:0 6px;display:flex}
input {width:100%;min-width:0;height:36px;accent-color:var(--accent);padding:0;margin:0;cursor:pointer;touch-action:none}
.scrub-preview {position:absolute;bottom:calc(100% + 14px);transform:translateX(-50%);pointer-events:none;
  --size:min(154px,32vw,28dvh);--inset:max(8px,calc(var(--size)/2 - 30px));
  left:clamp(var(--inset),calc(8px + (100% - 16px)*var(--fraction)),100% - var(--inset));
  background:var(--bg-surface);color:var(--text-primary);border:1px solid var(--border-subtle);border-radius:8px;
  padding:5px;box-shadow:0 3px 18px #0008;text-align:center;font-size:13px;font-variant-numeric:tabular-nums;white-space:nowrap}
.image {width:var(--size);height:min(220px,40dvh);margin-bottom:4px;background:var(--bg-input);border-radius:4px;overflow:hidden}
.webtoon {--size:min(168px,40vw,21dvh)}
.webtoon .image {height:calc(var(--size)*2.3)}
small {display:block;color:var(--text-secondary);margin-top:2px}
img {width:100%;height:100%;object-fit:contain}
</style>
