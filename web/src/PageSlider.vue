<script setup lang="ts">
import {computed, ref, watch} from 'vue'
import {vCancelImage} from './cancelImage'

const props = defineProps<{page:number; count:number; dir:'ltr'|'rtl'; url?:(page:number)=>string}>()
const emit = defineEmits<{jump:[number]}>()
const input = ref<HTMLInputElement>()
const target = ref<number>()
const thumbnail = ref('')
let pointer:number|undefined
defineExpose({input, focus:() => input.value?.focus({preventScroll:true})})

const fraction = computed(() => {
  const ratio = ((target.value ?? 1)-1) / Math.max(1,props.count-1)
  return props.dir==='rtl' ? 1-ratio : ratio
})
// Scrubbing never changes the reader's page or its prefetch targets.
let lastPreview=0
watch(target, (page,_,cleanup) => {
  if (!page || !props.url) {
    thumbnail.value=''
    return
  }
  // Bound thumbnail traffic even on long books with hundreds of slider steps.
  const src=props.url(page)+'&thumbnail=1'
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
  move(e)
}
function move(e:PointerEvent) {
  if (e.pointerId!==pointer) return
  const {left,width} = input.value!.getBoundingClientRect()
  const ratio = Math.max(0,Math.min(1,(e.clientX-left-8)/Math.max(1,width-16)))
  target.value = 1+Math.round((props.dir==='rtl' ? 1-ratio : ratio)*(props.count-1))
}
function cancel() {
  if (pointer!==undefined && input.value?.hasPointerCapture(pointer)) input.value.releasePointerCapture(pointer)
  pointer=undefined
  target.value=undefined
}
function finish(e:PointerEvent) {
  if (pointer!==e.pointerId) return
  move(e)
  const page=target.value!
  cancel()
  if (page!==props.page) emit('jump',page)
}
function key(e:KeyboardEvent) {
  if (pointer===undefined) return
  e.preventDefault()
  e.stopPropagation()
  if (e.key==='Escape') cancel()
}
watch([()=>props.count,()=>props.dir],cancel)
</script>

<template>
  <div class="track">
    <input ref="input" aria-label="页码" type="range" min="1" :max="count" :value="target ?? page" :dir="dir"
      @input="pointer===undefined && emit('jump',($event.target as HTMLInputElement).valueAsNumber)"
      @pointerdown.prevent="start" @pointermove="move" @pointerup="finish"
      @pointercancel="cancel" @lostpointercapture="cancel" @blur="cancel" @keydown="key">
    <div v-if="target" class="scrub-preview" :style="{'--fraction':fraction}">
      <div v-if="url" class="image">
        <img v-if="thumbnail" :key="thumbnail" v-cancel-image :src="thumbnail" alt="" @error="thumbnail=''">
      </div>
      <span>第 {{target}} 页</span>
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
.image {width:var(--size);height:min(220px,40dvh);margin-bottom:4px;background:#090a0d;border-radius:4px;overflow:hidden}
img {width:100%;height:100%;object-fit:contain}
</style>
