<script setup lang="ts">
import {computed,ref,watch,onMounted} from 'vue'
import {ChevronLeft,ChevronRight,ChevronsLeft,ChevronsRight,X} from '@lucide/vue'
const props=defineProps<{page:number;count:number;url:(page:number)=>string}>()
const emit=defineEmits<{close:[];select:[number]}>()
const dialog=ref<HTMLDialogElement>()
const grid=ref<HTMLElement>()
const failures=ref(new Set<number>())
const retries=ref<Record<number,number>>({})
function choose(page:number) {
  if (!failures.value.delete(page)) return emit('select',page)
  retries.value[page]=(retries.value[page]??0)+1
}
const sizes=[4,8,12,24,48]
const saved=Number(localStorage.getItem('reader.previewCount'))
const size=ref(sizes.includes(saved)?saved:8)
const group=ref(Math.floor((props.page-1)/size.value))
const last=computed(()=>Math.ceil(props.count/size.value)-1)
const start=computed(()=>group.value*size.value+1)
const end=computed(()=>Math.min(start.value+size.value-1,props.count))
const pages=computed(()=>Array.from({length:end.value-start.value+1},(_,i)=>start.value+i))
watch(size,(next,old)=>{
  const anchor=group.value===Math.floor((props.page-1)/old)?props.page-1:group.value*old
  group.value=Math.floor(anchor/next)
  localStorage.setItem('reader.previewCount',String(next))
})
watch([size,group],()=>grid.value?.scrollTo(0,0))
function key(e:KeyboardEvent){
  if((e.target as HTMLElement).matches('input,select'))return
  if(['ArrowRight','PageDown'].includes(e.key))group.value=Math.min(last.value,group.value+1)
  else if(['ArrowLeft','PageUp'].includes(e.key))group.value=Math.max(0,group.value-1)
  else return
  e.preventDefault()
}
function jump(input:HTMLInputElement){
  if(input.value && input.validity.valid)emit('select',input.valueAsNumber)
}
onMounted(()=>{
  dialog.value?.showModal()
  grid.value?.querySelector('[aria-current]')?.scrollIntoView({block:'nearest'})
})
</script>
<template>
<dialog ref="dialog" :class="{large:size===4}" aria-label="页面缩略图" @close="emit('close')" @keydown="key" @click.self="dialog?.close()">
  <header>
    <strong>页面缩略图</strong>
    <span aria-live="polite">{{start}}–{{end}} / {{count}}</span>
    <select v-model.number="size" aria-label="每组数量"><option v-for="s in sizes" :key="s" :value="s">{{s}} 张</option></select>
    <button autofocus aria-label="关闭" title="关闭" @click="dialog?.close()"><X/></button>
  </header>
  <div ref="grid" class="preview-grid" :style="{'--cols':size===4?2:size<=12?4:6}">
    <button v-for="p in pages" :key="p" :aria-current="p===page?'page':undefined" @click="choose(p)">
      <span v-if="failures.has(p)" class="retry">重新加载</span>
      <img v-else :src="url(p)+'&thumbnail=1'+(retries[p]?'&retry='+retries[p]:'')" alt="" loading="lazy" decoding="async" @error="failures.add(p)">
      <span>第 {{p}} 页</span>
    </button>
  </div>
  <footer>
    <button :disabled="!group" title="首页" aria-label="首页" @click="group=0"><ChevronsLeft/></button>
    <button :disabled="!group" title="上一页" aria-label="上一页" @click="group--"><ChevronLeft/></button>
    <input type="number" inputmode="numeric" aria-label="跳至页码" min="1" :max="count" :placeholder="String(page)" @keydown.enter.prevent="jump($event.target as HTMLInputElement)">
    <span>/ {{count}}</span>
    <button :disabled="group===last" title="下一页" aria-label="下一页" @click="group++"><ChevronRight/></button>
    <button :disabled="group===last" title="末页" aria-label="末页" @click="group=last"><ChevronsRight/></button>
  </footer>
</dialog>
</template>
<style scoped>
dialog[open]{display:grid;grid-template-rows:auto minmax(0,1fr) auto;width:min(96vw,1680px);height:auto;max-width:none;max-height:94dvh;padding:0;border:1px solid var(--border-subtle);border-radius:10px;background:var(--bg-surface);color:inherit;overflow:hidden}
dialog.large{width:min(96vw,1000px)}
dialog::backdrop{background:#07090de6}
header,footer{position:static;background:inherit;padding:8px 16px;gap:10px;height:auto;white-space:nowrap}
header span,footer span{font-variant-numeric:tabular-nums;color:#adb4c1;font-size:14px}
header select{margin-left:auto;width:auto}
footer input{width:74px;text-align:center}
footer{border-top:1px solid var(--border-subtle)}
button{background:transparent;border:0;display:grid;place-items:center;padding:0;width:40px;height:40px}
button:hover,button[aria-current]{color:var(--accent);background:var(--accent-soft)}
.preview-grid{display:grid;grid-template-columns:repeat(var(--cols),minmax(0,1fr));overflow:auto;align-content:start;align-items:start;gap:8px;padding:10px;overscroll-behavior:contain;background:#101217}
.preview-grid button{width:100%;height:auto;min-width:0;grid-template-columns:minmax(0,1fr);gap:4px;padding:4px;font-size:13px;font-variant-numeric:tabular-nums}
.preview-grid img,.retry{width:100%;display:block;height:auto;aspect-ratio:auto 2/3;object-fit:contain;background:#090a0d;border-radius:4px}
.preview-grid .retry{display:grid;place-items:center}
.preview-grid button[aria-current]{outline:2px solid var(--accent)}
@media(max-width:900px){.preview-grid{grid-template-columns:repeat(min(3,var(--cols)),minmax(0,1fr))}}
@media(max-width:600px){
dialog[open]{height:100dvh;max-height:100dvh;width:100vw;border:0;border-radius:0}
header,footer{gap:4px;padding:6px;font-size:14px}
header select{padding:6px}
header span{font-size:12px}
.preview-grid{grid-template-columns:repeat(2,minmax(0,1fr));padding:8px;gap:6px}
footer{padding-bottom:max(6px,env(safe-area-inset-bottom))}
}
</style>
