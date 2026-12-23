<script setup lang="ts">
import {computed, nextTick, ref, useId} from 'vue'
import {ChevronDown, Search} from '@lucide/vue'
import {libraries} from './library'

const props = defineProps<{modelValue:string[]; label:string; disabled?:boolean; busy?:boolean}>()
const emit = defineEmits<{'update:modelValue':[value:string[]]}>()
const id = useId()
const trigger = ref<HTMLButtonElement>()
const search = ref<HTMLInputElement>()
const query = ref('')
const opened = ref(false)
const placement = ref({left:'0px', top:'0px', width:'240px', maxHeight:'300px'})
const selected = computed(() => libraries.value.filter(library => props.modelValue.includes(library.id)))
const allSelected = computed(() => !!libraries.value.length && selected.value.length === libraries.value.length)
const visible = computed(() => {
  const term = query.value.trim().toLocaleLowerCase()
  return libraries.value.filter(library => library.name.toLocaleLowerCase().includes(term))
})
const summary = computed(() => allSelected.value || (!libraries.value.length && props.disabled) ? '全部书库' :
  !selected.value.length ? '未选择书库' :
    selected.value.length === 1 ? selected.value[0].name : `已选 ${selected.value.length} 个书库`)

function position() {
  const bounds = trigger.value?.getBoundingClientRect()
  if (!bounds) return
  const width = Math.min(Math.max(bounds.width, 250), window.innerWidth - 24)
  const below = window.innerHeight - bounds.bottom - 12
  const above = bounds.top - 12
  const height = Math.min(320, Math.max(below, above) - 6)
  placement.value = {
    left:`${Math.max(12, Math.min(bounds.left, window.innerWidth - width - 12))}px`,
    top:`${below >= above ? bounds.bottom + 6 : Math.max(12, bounds.top - height - 6)}px`,
    width:`${width}px`,
    maxHeight:`${height}px`,
  }
}

async function onToggle(event: Event) {
  opened.value = (event as ToggleEvent).newState === 'open'
  if (!opened.value) return
  await nextTick()
  search.value?.focus()
}

function beforeToggle(event: Event) {
  if ((event as ToggleEvent).newState !== 'open') return
  query.value = ''
  position()
}

function change(event: Event, library?:string) {
  const input = event.target as HTMLInputElement
  const allowed = input.checked
  input.checked = library ? props.modelValue.includes(library) : allSelected.value
  if (props.disabled || props.busy) return
  emit('update:modelValue', library
    ? allowed ? [...props.modelValue, library] : props.modelValue.filter(id => id !== library)
    : allowed ? libraries.value.map(library => library.id) : [])
}
</script>

<template>
  <div class="reader-library-select">
    <button ref="trigger" type="button" class="select-trigger" :popovertarget="id"
      :disabled="disabled" :aria-label="label + ' 可访问书库：' + summary" :aria-expanded="opened"
      :aria-busy="busy || undefined">
      <span>{{ summary }}</span><ChevronDown :size="16" aria-hidden="true"/>
    </button>
    <div :id="id" popover class="library-options" :style="placement"
      role="group" aria-label="选择可访问书库" @beforetoggle="beforeToggle" @toggle="onToggle">
      <div class="search-field">
        <Search :size="16" aria-hidden="true"/>
        <input ref="search" v-model="query" type="search" aria-label="搜索书库" autocomplete="off">
      </div>
      <label class="library-option all-option">
        <input type="checkbox" :checked="allSelected" :indeterminate="!allSelected && !!selected.length"
          :disabled="disabled || !libraries.length" :aria-disabled="busy || undefined" @change="change($event)">
        <span>全部书库</span>
      </label>
      <div class="library-list">
        <label v-for="library in visible" :key="library.id" class="library-option">
          <input type="checkbox" :checked="modelValue.includes(library.id)" :disabled="disabled" :aria-disabled="busy || undefined"
            @change="change($event, library.id)">
          <span>{{ library.name }}</span>
        </label>
        <p v-if="!visible.length" class="no-options" role="status">{{ libraries.length ? '没有匹配的书库' : '暂无书库' }}</p>
      </div>
    </div>
  </div>
</template>

<style scoped>
.reader-library-select {min-width:0; width:100%; max-width:300px}
.select-trigger {display:flex; align-items:center; justify-content:space-between; gap:10px; width:100%; text-align:left; font-weight:400}
.select-trigger span {min-width:0; overflow:hidden; text-overflow:ellipsis; white-space:nowrap}
.select-trigger svg {flex:none}
.select-trigger:disabled {opacity:.65}
.library-options {
  position:fixed; inset:auto; margin:0; padding:0; box-sizing:border-box;
  color:var(--text-primary); background:var(--bg-elevated); border:1px solid var(--border-strong);
  border-radius:6px; box-shadow:var(--shadow-lg); overflow:hidden;
}
.library-options:is(:popover-open,.\:popover-open) {display:flex; flex-direction:column}
.search-field {display:flex; align-items:center; gap:8px; padding:8px 10px}
.search-field svg {flex:none; color:var(--text-muted)}
.search-field input {min-width:0; width:100%; padding:5px 7px}
.library-list {min-height:0; overflow-y:auto; overscroll-behavior:contain; padding:4px}
.library-option {display:flex; align-items:center; gap:8px; min-height:36px; padding:6px 9px; font-size:13px; cursor:pointer}
.library-option:hover {background:var(--bg-hover)}
.library-option input {flex:none; width:15px; height:15px; margin:0; accent-color:var(--accent)}
.library-option span {min-width:0; overflow-wrap:anywhere}
.all-option {flex:none; padding:9px 13px; border-bottom:1px solid var(--border-subtle)}
.no-options {padding:8px 9px; margin:0; color:var(--text-muted); font-size:13px}
</style>
