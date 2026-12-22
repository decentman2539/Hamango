<script setup lang="ts">
import {computed,ref,nextTick,onMounted,onBeforeUnmount} from 'vue'
import {Check,ListChecks,X} from '@lucide/vue'
import {pageOrder} from './bookDetail'
import {updateAdPages} from './bookEdits'
import {user} from './session'
import PageThumbnail from './PageThumbnail.vue'
import PreviewRail from './PreviewRail.vue'
import {previewWindow} from './previewWindow'
const props=defineProps<{
  page:number; order:ReturnType<typeof pageOrder>; url:(page:number)=>string
  webtoon?:boolean; bookId:string; version:string; ads:number[]; showAds:boolean
}>()
const emit=defineEmits<{close:[];select:[number,boolean];saved:[number[]]}>()
const dialog=ref<HTMLDialogElement>()
const grid=ref<HTMLElement>()
const reveal=ref(props.showAds)
const total=computed(()=>props.order.count+(props.showAds?0:props.ads.length))
const order=computed(()=>pageOrder(total.value,reveal.value?[]:props.ads))
const count=computed(()=>order.value.count)
const current=computed(()=>props.order.physical(props.page))
const page=computed(()=>order.value.ordinal(current.value))
const gap=8
const width=ref(0), height=ref(0), top=ref(0)
const columns=computed(()=>Math.max(2,Math.floor((width.value+gap)/(props.webtoon ? 176 : 166))))
const pitch=computed(()=>{
  const cell=(width.value+gap)/columns.value
  return props.webtoon ? Math.round((cell-gap-8)*2.3)+30+gap : Math.round(cell*1.4)+22
})
const fullHeight=computed(()=>Math.ceil(count.value/columns.value)*pitch.value-gap)
const windowRows=computed(()=>previewWindow(count.value,columns.value,pitch.value,gap,top.value,height.value))
const pages=computed(()=>width.value ? windowRows.value.pages.map(n=>({n,physical:order.value.physical(n)})) : [])
function visibleAnchor(){
  const {start,end}=windowRows.value
  return page.value>=start && page.value<=end ? page.value : Math.floor((start+end)/2)
}
function scroll(){
  cancelHold()
  top.value=Math.max(0,grid.value!.scrollTop)
}
function center(n:number){
  const row=Math.floor((n-1)/columns.value)
  top.value=Math.max(0,Math.min(fullHeight.value-height.value,(row+.5)*pitch.value-(height.value+gap)/2))
  // Set the window before the browser can request thumbnails in the first row.
  nextTick(()=>{if(grid.value)grid.value.scrollTop=top.value})
}
function measure(){
  const el=grid.value
  if(!el || !el.clientWidth)return
  const anchor=width.value ? visibleAnchor() : page.value
  const resized=width.value!==el.clientWidth-16
  width.value=el.clientWidth-16
  height.value=Math.max(1,el.clientHeight-16)
  if(resized)center(anchor)
  else top.value=el.scrollTop
}
const observer=new ResizeObserver(measure)
const hidden=computed(()=>new Set(props.ads))
const selected=ref(new Set<number>())
const selecting=ref(false)
const saving=ref(false)
defineExpose({saving})
const error=ref('')
const suggestions=ref<number[]>([])
const canEdit=computed(()=>user.value?.admin && total.value>1)
const additions=computed(()=>Array.from(selected.value).filter(p=>!hidden.value.has(p)))
const allHidden=computed(()=>additions.value.length+hidden.value.size===total.value)
const canRestore=computed(()=>selected.value.size>additions.value.length)
const anchor=ref(0)
function toggleReveal(){
  const first=order.value.physical(visibleAnchor())
  reveal.value=!reveal.value
  center(order.value.ordinal(first))
}
function reset(){
  selecting.value=false
  selected.value.clear()
  error.value=''
  anchor.value=0
}
function toggle(p:number){
  if(saving.value)return
  error.value=''
  if(selected.value.delete(p)){
    if(anchor.value===p)anchor.value=Array.from(selected.value).at(-1)??0
  }else{
    selected.value.add(p)
    anchor.value=p
  }
}
function selectTail(){
  if(!anchor.value)return
  const set=new Set(selected.value)
  for(let p=anchor.value;p<=total.value;p++)if(!hidden.value.has(p))set.add(p)
  selected.value=set
}
function suggest(){
  selecting.value=true
  selected.value=new Set(suggestions.value)
  anchor.value=suggestions.value[0]!
  center(order.value.ordinal(anchor.value))
}
async function save(restore:boolean){
  if(saving.value)return
  const next=restore?props.ads.filter(p=>!selected.value.has(p)):[...props.ads,...additions.value].sort((a,b)=>a-b)
  saving.value=true
  error.value=''
  try{
    await updateAdPages(props.bookId,props.version,props.ads,next)
    emit('saved',next)
  }catch(e){
    error.value=e instanceof Error && !(e instanceof TypeError)?e.message:'保存失败，请重试'
  }finally{saving.value=false}
}
let hold:number|undefined
let origin:{x:number;y:number}|undefined
let held=0
function cancelHold(){
  window.clearTimeout(hold)
  origin=undefined
}
function press(e:PointerEvent,p:number){
  cancelHold()
  held=0
  if(!canEdit.value || selecting.value || !e.isPrimary || e.button!==0)return
  origin={x:e.clientX,y:e.clientY}
  const button=e.currentTarget as HTMLElement
  hold=window.setTimeout(()=>{
    // The selection toolbar can move the grid under a stationary pointer.
    button.setPointerCapture(e.pointerId)
    held=p
    selecting.value=true
    toggle(p)
    cancelHold()
  },480)
}
function moved(e:PointerEvent){
  if(origin && Math.hypot(e.clientX-origin.x,e.clientY-origin.y)>10)cancelHold()
}
function choose(p:number){
  if(held===p){held=0;return}
  if(selecting.value)toggle(p)
  else emit('select',p,reveal.value)
}
function key(e:KeyboardEvent){
  if((e.target as HTMLElement).matches('input'))return
  const el=grid.value!
  switch(e.key){
    case 'Home':el.scrollTop=0;break
    case 'End':el.scrollTop=el.scrollHeight;break
    case 'PageDown':case 'ArrowRight':el.scrollTop+=height.value;break
    case 'PageUp':case 'ArrowLeft':el.scrollTop-=height.value;break
    default:return
  }
  e.preventDefault()
}
function jump(input:HTMLInputElement){
  if(!input.value||!input.validity.valid)return
  if(selecting.value)center(input.valueAsNumber)
  else emit('select',order.value.physical(input.valueAsNumber),reveal.value)
}
function escape(e:Event){
  if(saving.value||selecting.value)e.preventDefault()
  if(!saving.value)reset()
}
const request=new AbortController()
onBeforeUnmount(()=>{cancelHold();observer.disconnect();request.abort()})
onMounted(async()=>{
  dialog.value?.showModal()
  measure()
  observer.observe(grid.value!)
  if(!canEdit.value)return
  try{
    const response=await fetch('/api/books/'+props.bookId+'/ad-suggestions',{signal:request.signal,priority:'low'})
    if(!response.ok)return
    const result=await response.json()
    if(result.fileVersion===props.version)suggestions.value=result.pages??[]
  }catch{ /* Optional suggestions do not block navigation or editing. */ }
})
</script>
<template>
<dialog ref="dialog" aria-label="页面缩略图" @cancel="escape" @close="emit('close')" @keydown="key" @click.self="!saving && !selecting && dialog?.close()">
  <header>
    <div class="bar">
      <strong>{{selecting?'已选 '+selected.size+' 页':'页面缩略图'}}</strong>
      <span class="range">{{windowRows.start}}–{{windowRows.end}} / {{count}}</span>
      <input type="number" inputmode="numeric" aria-label="跳至页码" min="1" :max="count" :placeholder="String(page)" @keydown.enter.prevent="jump($event.target as HTMLInputElement)">
      <button v-if="canEdit && !selecting" title="选择页面" aria-label="选择页面" @click="selecting=true"><ListChecks/></button>
      <button autofocus :disabled="saving" :aria-label="selecting?'取消选择':'关闭'" :title="selecting?'取消选择':'关闭'" @click="selecting?reset():dialog?.close()"><X/></button>
    </div>
    <div v-if="selecting || ads.length || suggestions.length" class="ad-actions">
      <template v-if="selecting">
        <button v-if="!canRestore" :disabled="!anchor || saving" @click="selectTail">选至末页</button>
        <button v-if="canRestore" :disabled="saving" @click="save(true)">恢复正文</button>
        <button v-if="!canRestore || additions.length" class="commit" :disabled="!additions.length || allHidden || saving" @click="save(false)">标记广告</button>
        <span v-if="allHidden" role="alert">至少保留一页正文</span>
        <span v-else>对所有读者生效</span>
      </template>
      <template v-else>
        <button v-if="ads.length" :aria-label="reveal?'隐藏广告页':'显示广告页'" @click="toggleReveal">{{reveal?'隐藏广告页':'显示广告页'}} · {{ads.length}}</button>
        <button v-if="suggestions.length" @click="suggest">选择疑似广告 · {{suggestions.length}}</button>
      </template>
      <span v-if="error" role="alert">{{error}}</span>
    </div>
  </header>
  <div class="preview-viewport">
    <div ref="grid" class="preview-grid" tabindex="0" @scroll.passive="scroll">
      <div class="preview-rows" :style="{
        height:fullHeight+'px',paddingTop:windowRows.renderRow*pitch+'px',gap:gap+'px',
        gridTemplateColumns:'repeat('+columns+',minmax(0,1fr))',gridAutoRows:(pitch-gap)+'px'
      }">
      <PageThumbnail v-for="{n,physical} in pages" :key="url(physical)" :src="url(physical)" :page="n"
        :aria-current="physical===current?'page':undefined"
        :aria-pressed="selecting?selected.has(physical):undefined" :class="{selected:selected.has(physical)}"
        @pointerdown="press($event,physical)" @pointermove="moved" @pointerup="cancelHold" @pointercancel="cancelHold"
        @pointerleave="cancelHold" @contextmenu="canEdit && $event.preventDefault()" @select="choose(physical)">
        <span v-if="reveal && hidden.has(physical)" class="ad-label">广告</span>
        <span v-if="selecting" class="check"><Check v-if="selected.has(physical)" :size="16"/></span>
      </PageThumbnail>
      </div>
    </div>
    <PreviewRail :target="grid" :top="top" :viewport="height" :content="fullHeight"
      label="滚动页面缩略图" :range="windowRows.start+'–'+windowRows.end+' / '+count"/>
  </div>
</dialog>
</template>
<style scoped>
dialog[open]{display:grid;grid-template-rows:auto minmax(0,1fr);width:min(96vw,1680px);height:94dvh;max-width:none;max-height:94dvh;padding:0;border:1px solid var(--border-subtle);border-radius:10px;background:var(--bg-surface);color:inherit;overflow:hidden}
dialog::backdrop{background:#07090de6}
header{display:block}
.bar,.ad-actions{display:flex;align-items:center;gap:8px}
.ad-actions{flex-wrap:wrap;padding-top:4px;font-size:13px}
.ad-actions button{display:inline-flex;width:auto;height:32px;padding:0 10px;border:1px solid var(--border-subtle)}
.ad-actions .commit{background:var(--brand);color:var(--accent-text);border:0}
.ad-actions [role=alert]{color:var(--error);white-space:normal}
header{position:static;background:inherit;padding:8px 16px;gap:10px;height:auto;white-space:nowrap}
header span{font-variant-numeric:tabular-nums;color:var(--text-secondary);font-size:14px}
header input{margin-left:auto;width:72px;text-align:center;min-width:0}
button{background:transparent;border:0;display:grid;place-items:center;padding:0;width:40px;height:40px}
button:hover,button[aria-current]{color:var(--accent);background:var(--accent-soft)}
.preview-viewport{background:var(--bg-canvas)}
.preview-grid{overflow:auto;padding:8px;overscroll-behavior:contain}
.preview-rows{display:grid;align-content:start;box-sizing:border-box}
.preview-grid button{position:relative;touch-action:pan-y;user-select:none;-webkit-touch-callout:none;width:100%;height:100%;min-width:0;min-height:0;grid-template-columns:minmax(0,1fr);grid-template-rows:minmax(0,1fr) 18px;gap:4px;padding:4px;font-size:13px;font-variant-numeric:tabular-nums}
.preview-grid :deep(:is(img,.retry,.waiting)){height:100%;min-height:0;aspect-ratio:auto}
.preview-grid button[aria-current]{outline:2px solid var(--accent)}
.preview-grid button.selected{outline:2px solid var(--accent);background:var(--accent-soft)}
.check,.ad-label{position:absolute;top:10px;background:#101217cc;color:#fff;border-radius:5px}
.check{right:10px;width:22px;height:22px;display:grid;place-items:center;border:1.5px solid #fffe}
.selected .check{background:var(--brand);color:var(--accent-text);border-color:transparent}
.ad-label{left:10px;padding:2px 6px}
@media(max-width:600px){
dialog[open]{height:100dvh;max-height:100dvh;width:100vw;border:0;border-radius:0}
header{gap:4px;padding:6px;font-size:14px}
.bar,.ad-actions{gap:4px}
.bar button{width:32px}
.ad-actions button{padding:0 7px}
header span{font-size:12px}
header input{width:52px;padding-inline:2px}
header strong{font-size:13px}
@media(max-width:359px){.range{display:none}}
}
</style>
