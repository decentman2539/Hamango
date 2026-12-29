<script setup lang="ts">
import {computed,ref,useId} from 'vue'
import {ArrowDown,ArrowUp,ArrowUpDown,BookOpen,CalendarDays,Check,ChevronDown,Clock3,File,HardDrive,Layers,ListOrdered,RefreshCw,Shuffle,Type} from '@lucide/vue'

const props=defineProps<{series?:boolean;modelValue:string}>()
const emit=defineEmits<{'update:modelValue':[value:string]}>()
const panelId=useId()
const trigger=ref<HTMLButtonElement>()
const panel=ref<HTMLElement>()
const label=computed(()=>props.series?'系列排序':'排序')
const fields=computed(()=>[
  {name:'默认排序',icon:ListOrdered,keys:[props.series?'':'series']},
  {name:props.series?'系列名':'书名',icon:Type,keys:props.series?['name-asc','name-desc']:['title','title-desc']},
  {name:'入库时间',icon:CalendarDays,keys:props.series?['added-asc','added-desc']:['oldest','newest']},
  {name:'更新时间',icon:RefreshCw,keys:['updated-asc','updated-desc']},
  {name:'阅读时间',icon:Clock3,keys:['read-asc','read-desc']},
  {name:'发行时间',icon:BookOpen,keys:['release-asc','release-desc']},
  ...(props.series?[
    {name:'卷数',icon:Layers,keys:['volumes-asc','volumes-desc']},
    {name:'随机排序',icon:Shuffle,keys:['random']}
  ]:[
    {name:'页数',icon:Layers,keys:['pages-asc','pages-desc']},
    {name:'文件名',icon:File,keys:['file-name-asc','file-name-desc']},
    {name:'文件大小',icon:HardDrive,keys:['file-size-asc','file-size-desc']}
  ])
])
const selected=computed(()=>fields.value.find(f=>f.keys.includes(props.modelValue))??fields.value[0])
const direction=(i:number)=>i?'降序':'升序'
function choose(value:string){
  panel.value?.hidePopover()
  trigger.value?.focus({preventScroll:true})
  emit('update:modelValue',value)
}
function positionPanel() {
  const el=panel.value!
  if(!el.matches(':popover-open'))return
  const rect=trigger.value!.getBoundingClientRect()
  el.style.left=Math.max(8,rect.right-el.offsetWidth)+'px'
  el.style.top=Math.max(8,Math.min(rect.bottom+6,innerHeight-el.offsetHeight-8))+'px'
}
function navigate(e:KeyboardEvent){
  const button=e.target as HTMLButtonElement
  const row=button.closest('.sort-row')
  if(!row || !['ArrowDown','ArrowUp','ArrowLeft','ArrowRight'].includes(e.key))return
  e.preventDefault()
  const rows=Array.from(panel.value!.querySelectorAll('.sort-row'))
  const index=rows.indexOf(row)
  const horizontal=e.key==='ArrowLeft'||e.key==='ArrowRight'
  const target=horizontal ? row : rows[(index+(e.key==='ArrowUp'?-1:1)+rows.length)%rows.length]
  const options=target.querySelectorAll('button')
  const desc=horizontal ? e.key==='ArrowRight' : button.matches('button:last-of-type:not(:only-of-type)')
  options[desc ? options.length-1 : 0].focus()
}
defineExpose({focus:()=>trigger.value?.focus({preventScroll:true})})
</script>
<template>
  <button ref="trigger" class="shelf-sort" :title="label" :aria-label="label" :popovertarget="panelId" :value="modelValue">
    <component :is="selected.keys.length===1?ArrowUpDown:selected.keys[1]===modelValue?ArrowDown:ArrowUp" :size="16"/>
    <span>{{selected.name}}</span><ChevronDown :size="14"/>
  </button>
  <div ref="panel" :id="panelId" popover="auto" class="sort-panel" role="group" :aria-label="label+'方式'" @toggle="positionPanel" @keydown="navigate">
    <div v-for="field in fields" :key="field.name" class="sort-row" :class="{chosen:field===selected}">
      <component :is="field.icon" :size="16"/>
      <button v-if="field.keys.length===1" :value="field.keys[0]" :autofocus="field===selected" :aria-pressed="field===selected" @click="choose(field.keys[0])">{{field.name}}<Check v-if="field===selected" :size="16"/></button>
      <template v-else>
        <span>{{field.name}}</span>
        <button v-for="(value,i) in field.keys" :key="value" :value="value" :aria-label="field.name+direction(i)" :title="field.name+direction(i)" :autofocus="value===modelValue" :aria-pressed="value===modelValue" @click="choose(value)">
          <component :is="i?ArrowDown:ArrowUp" :size="17"/>
        </button>
      </template>
    </div>
  </div>
</template>
<style scoped>
.shelf-sort{gap:7px;height:40px;padding:0 10px}
.sort-panel{position:fixed;inset:8px auto auto 8px;margin:0;padding:6px;width:min(244px,calc(100vw - 16px));max-height:calc(100dvh - 16px);background:var(--bg-elevated);color:var(--text-primary);box-shadow:0 10px 32px #0007;border:1px solid var(--border-strong);border-radius:8px;overflow:auto}
.sort-row{display:flex;align-items:center;gap:4px;min-height:36px;padding:0 4px 0 10px;font-size:14px;border-radius:5px}
.sort-row>svg{margin-right:6px;color:var(--text-secondary)}
.sort-row>span,.sort-row>button:only-of-type{flex:1}
.sort-row button{padding:0;width:36px;height:36px;border:0;background:none;justify-content:center;color:var(--text-secondary)}
.sort-row button:only-of-type{justify-content:space-between;padding-right:10px;color:inherit}
.sort-row button:hover,.chosen{background:var(--bg-hover)}
.sort-row button[aria-pressed=true]:not(:only-of-type){background:var(--accent-soft);color:var(--accent)}
.chosen,.chosen>svg{color:var(--accent)}
@media(max-width:600px){.shelf-sort span,.shelf-sort svg:last-child{display:none}}
@media(pointer:coarse){.sort-row{min-height:42px}}
</style>
