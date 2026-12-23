<script setup lang="ts">
import {BookPlus, CheckCheck, ListChecks, Undo2, X} from '@lucide/vue'
import {computed, defineAsyncComponent, onBeforeUnmount, ref} from 'vue'
import RemoveBooks from './RemoveBooks.vue'
import {message, seriesPath} from './library'
import type {FolderRef} from './CollectionData'
import {favoriteURL, setSeriesFavorite} from './seriesFavorites'
import {marks, markKinds, setMark, type MarkKind} from './bookMarks'
import {setVolumeReadStatuses} from './readStatus'

const ReadListDialog = defineAsyncComponent(()=>import('./ReadListDialog.vue'))
const choosingList = ref(false)
const props = defineProps<{
  books:{id:string; title:string; pages:number}[]
  series?:FolderRef[]
  search?:boolean
}>()
const selected = defineModel<string[]>({required:true})
const saving = defineModel<boolean>('saving', {required:true})
const emit = defineEmits<{changed:[]; removed:[count:number]; confirming:[open:boolean]}>()
const keys = computed(()=>new Set(selected.value))
const books = computed(()=>props.books.filter(book=>keys.value.has(book.id)))
const series = computed(()=>props.series?.filter(s=>keys.value.has(seriesPath(s))) ?? [])
const count = computed(()=>[
  series.value.length && series.value.length+' 个系列',
  books.value.length && books.value.length+' 卷',
].filter(Boolean).join(' · '))
const all = computed(()=>[
  ...(!props.search || series.value.length ? props.series?.map(seriesPath) ?? [] : []),
  ...(!props.search || books.value.length ? props.books.map(b=>b.id) : [])
])
const selectLabel = computed(()=>!props.search ? '全选本页' : !series.value.length ? '全选已加载卷册' :
  !books.value.length ? '全选已加载系列' : '全选已加载项')
function removed(count:number) {
  selected.value = []
  emit('removed',count)
}
function escape(event:KeyboardEvent) {
  if (selected.value.length && event.key==='Escape' && !saving.value && !document.querySelector('dialog[open], [aria-modal=true]') &&
      !(event.target instanceof HTMLElement && event.target.closest('input:not([type=checkbox]), textarea, select'))) selected.value = []
}
let mounted = true
document.addEventListener('keydown',escape)
onBeforeUnmount(() => {
  document.removeEventListener('keydown',escape)
  mounted = false
})
async function save(kind:MarkKind) {
  if (saving.value) return
  const ids = books.value.map(b=>b.id)
  const folders = series.value
  saving.value = true
  message.value = ''
  try {
    if (ids.length) await setMark(kind,ids)
    for (const folder of folders) {
      if (!mounted) return
      await setSeriesFavorite(favoriteURL({folder}),true)
    }
    if (mounted) {
      message.value = '已加入' + marks[kind].title
      selected.value = []
    }
  } catch {
    if (mounted) message.value = '无法加入' + marks[kind].title + '，请重试'
  } finally { if (mounted) saving.value = false }
}

async function mark(completed:boolean) {
  if (saving.value) return
  const targets = books.value
  saving.value = true
  message.value = ''
  const failed = await setVolumeReadStatuses(targets, completed)
  if (!mounted) return
  selected.value = failed
  saving.value = false
  message.value = failed.length
    ? `已保存 ${targets.length-failed.length} 卷，剩余 ${failed.length} 卷可重试`
    : `已将 ${targets.length} 卷标记为${completed?'已读':'未读'}`
  if (targets.length > failed.length) emit('changed')
}
</script>
<template>
  <div v-if="count" class="selection-dock">
    <div role="group" aria-label="批量操作" class="selection-bar">
      <div class="summary">
        <span class="selected-count" aria-live="polite"><ListChecks :size="19" aria-hidden="true"/>已选择 {{count}}</span>
        <button class="select-all" :disabled="saving || selected.length===all.length" @click="selected=all">{{selectLabel}}</button>
      </div>
      <div class="commands">
        <template v-if="!series.length">
          <button :disabled="saving" aria-label="标记已读" @click="mark(true)"><CheckCheck :size="18"/><span>已读</span></button>
          <button :disabled="saving" aria-label="标记未读" @click="mark(false)"><Undo2 :size="17"/><span>未读</span></button>
        </template>
        <button v-for="kind in series.length ? ['favorite'] as const : markKinds" :key="kind" :disabled="saving" @click="save(kind)">
          <component :is="marks[kind].icon" :size="17" aria-hidden="true"/><span>{{marks[kind].action}}</span>
        </button>
        <button v-if="!series.length" :disabled="saving" aria-label="加入书单" @click="choosingList=true"><BookPlus :size="17"/><span>书单</span></button>
        <RemoveBooks label="删除" :books="books" :series="series" :disabled="saving"
          @confirming="emit('confirming',$event)" @saving="saving=$event" @removed="removed"/>
      </div>
      <button class="cancel" aria-label="取消选择" title="取消选择 (Esc)" :disabled="saving" @click="selected=[]"><X :size="18"/></button>
    </div>
  </div>
  <ReadListDialog v-if="choosingList && count" :books="selected" @dismiss="choosingList=false" @joined="text=>{choosingList=false;selected=[];message=text}"/>
</template>

<style scoped>
.selection-dock {
  position:fixed;z-index:18;inset:auto 12px calc(18px + env(safe-area-inset-bottom)) 12px;
  pointer-events:none;container-type:inline-size;
}
@media(min-width:900px) {
  :global(.app-shell:not(.sidebar-collapsed) .selection-dock) {left:calc(var(--sidebar-width) + 12px)}
}
.selection-bar {
  pointer-events:auto;display:flex;align-items:center;gap:10px;width:fit-content;max-width:100%;
  margin:auto;padding:8px 10px 8px 14px;border-radius:17px;
  background:var(--bg-elevated);color:var(--text-primary);border:1px solid var(--border-strong);
  box-shadow:0 8px 32px #0003,0 2px 6px #0002;font-size:14px;
}
.summary,.commands,.selected-count {display:flex;align-items:center;gap:4px}
.summary {gap:9px}
.selected-count {gap:7px;white-space:nowrap;font-weight:650;color:var(--accent);font-variant-numeric:tabular-nums}
.selection-bar :deep(button) {border:0;background:transparent;font-size:inherit;padding:9px;line-height:1.3;border-radius:9px;white-space:nowrap}
.selection-bar button:hover:not(:disabled) {background:var(--bg-hover)}
.selection-bar .select-all {font-size:13px;padding:7px 9px;background:var(--bg-input)}
.commands {padding-left:10px;border-left:1px solid var(--border-strong)}
.commands :deep(.remove-books:not(.armed)) {background:color-mix(in srgb,var(--error) 10%, transparent)}
.commands :deep(.remove-books.armed) {background:#c73042;color:white}
@container (min-width:791px) {
  .commands :deep(.remove-books) {min-width:76px}
}
.selection-bar .cancel {color:var(--text-secondary);padding:8px}
@container (max-width:790px) {
  .selection-bar {display:grid;grid-template-columns:1fr auto;padding:6px 10px 8px;gap:4px 8px;width:min(100%,470px)}
  .summary {justify-content:space-between;gap:4px;padding-left:5px}
  .selected-count {font-size:13px}
  .commands {grid-area:2/1/3/-1;border:0;border-top:1px solid var(--border-subtle);padding:6px 0 0;gap:2px}
  .commands :deep(button) {flex:1;flex-direction:column;gap:4px;font-size:12px;padding:6px 0}
  .commands :deep(.remove-books.armed) {flex:1;min-width:max-content;font-size:12px;padding:5px 2px;align-self:stretch}
}
@container (max-width:365px) {
  .selected-count svg {display:none}
  .selected-count,.selection-bar .select-all {font-size:12px}
  .selection-bar {padding-inline:6px;column-gap:0}
  .selection-bar .select-all {padding:7px 5px}
  .commands :deep(button),.commands :deep(.remove-books.armed) {font-size:11px}
}
@media(prefers-reduced-motion:no-preference) {
  .selection-bar {animation:appear .16s var(--ease-out)}
  @keyframes appear {from {opacity:0;transform:translateY(8px)}}
}
</style>
