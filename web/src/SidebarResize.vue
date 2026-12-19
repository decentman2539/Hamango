<script lang="ts">
const key = 'hamango.sidebarWidth'
const min = 224, initial = 248, ceiling = 440
export function sidebarPreference() {
  try {
    const saved = Number(localStorage.getItem(key))
    if (saved >= min && saved <= ceiling) return saved
  } catch { /* Preferences are optional. */ }
  return initial
}
</script>
<script setup lang="ts">
import {computed, onBeforeUnmount, onMounted, ref} from 'vue'

const width = defineModel<number>({required:true})
const max = ref(limit())
const dragging = ref(false)
let offset = 0
let pointer: number | undefined
function limit() { return Math.min(ceiling, Math.floor(innerWidth * .38)) }
function clamp(px:number) { return Math.max(min, Math.min(max.value, Math.round(px))) }
const current = computed(() => clamp(width.value))
function resize() { max.value = limit() }
onMounted(() => window.addEventListener('resize', resize))
onBeforeUnmount(() => window.removeEventListener('resize', resize))
function save(px:number) {
  const next = clamp(px)
  width.value = next
  try { localStorage.setItem(key,String(next)) } catch { /* use this tab */ }
}
function start(event:PointerEvent) {
  if (event.button !== 0 || !event.isPrimary || pointer !== undefined) return
  const handle = event.currentTarget as HTMLElement
  handle.setPointerCapture(event.pointerId)
  pointer = event.pointerId
  offset = event.clientX - current.value
  dragging.value = true
}
function move(event:PointerEvent) {
  if (event.pointerId === pointer) width.value = clamp(event.clientX - offset)
}
function finish(event:PointerEvent) {
  if (event.pointerId !== pointer) return
  pointer = undefined
  dragging.value = false
  save(current.value)
}
function adjust(event:KeyboardEvent) {
  const step = event.shiftKey ? 32 : 8
  switch (event.key) {
    case 'ArrowLeft': save(current.value-step); break
    case 'ArrowRight': save(current.value+step); break
    case 'Home': save(min); break
    case 'End': save(max.value); break
    case 'Enter': save(initial); break
    default: return
  }
  event.preventDefault()
}
</script>

<template>
  <div class="splitter" :class="{dragging}" role="separator" tabindex="0" aria-orientation="vertical"
    aria-label="调整侧边栏宽度" title="拖动调整侧边栏宽度，双击还原" aria-controls="sidebar-nav"
    :aria-valuenow="current" :aria-valuemin="min" :aria-valuemax="max"
    @keydown="adjust" @dblclick="save(initial)" @pointerdown.prevent="start" @pointermove="move" @pointerup="finish" @lostpointercapture="finish"/>
</template>

<style scoped>
.splitter {position:absolute;inset:0 -6px 0 auto;width:10px;cursor:col-resize;touch-action:none;z-index:1}
.splitter::after {content:'';position:absolute;inset:0 4px;background:var(--accent);opacity:0;transition:opacity .15s}
.splitter:is(:hover,:focus-visible,.dragging)::after {opacity:.9}
@media(max-width:899px){.splitter{display:none}}
</style>
