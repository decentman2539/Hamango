<script lang="ts">
import {historyPositions} from './shelfScroll'
const positions = historyPositions<{page:number; fraction:number}>()
</script>
<script setup lang="ts">
import {computed, nextTick, onBeforeUnmount, onMounted, ref} from 'vue'
import {useRoute} from 'vue-router'
import PageThumbnail from './PageThumbnail.vue'

const props = defineProps<{count:number; url:(page:number) => string}>()
const emit = defineEmits<{select:[page:number]}>()
const strip = ref<HTMLElement>()
const heading = ref<HTMLElement>()
const gap = 12
const visibleRows = 3
const width = ref(0)
const scrollTop = ref(0)
const entry = positions.key(useRoute().fullPath)
const columns = computed(() => Math.max(2, Math.min(10, Math.floor((width.value + gap) / 142))))
const rowHeight = computed(() => Math.round(((width.value + gap) / columns.value - gap) * 1.5))
const pitch = computed(() => rowHeight.value + gap)
const rows = computed(() => Math.ceil(props.count / columns.value))
const gridHeight = (n:number) => n * pitch.value - gap
const lastTopRow = computed(() => Math.max(0, rows.value - visibleRows))

// Include partially visible rows, but not the gaps between them.
const firstRow = computed(() => Math.floor((scrollTop.value + gap) / pitch.value))
const afterRow = computed(() => Math.ceil((scrollTop.value - gap) / pitch.value) + visibleRows)
const start = computed(() => 1 + firstRow.value * columns.value)
const end = computed(() => Math.min(props.count, afterRow.value * columns.value))

// Keep one extra row on each side, independent of the length of the book.
const renderRow = computed(() => Math.max(0, firstRow.value - 1))
const pages = computed(() => {
  const first = 1 + renderRow.value * columns.value
  const last = Math.min(props.count, end.value + columns.value)
  return Array.from({length:last - first + 1}, (_,i) => first + i)
})

function scroll() {
  scrollTop.value = Math.max(0, Math.min(strip.value!.scrollTop, lastTopRow.value * pitch.value))
}
async function measure() {
  const el = strip.value!
  const nextWidth = el.clientWidth
  if (!nextWidth || width.value === nextWidth) return
  const saved = width.value ? undefined : positions.get(entry)
  const anchor = width.value ? start.value - 1 : saved?.page ?? 0
  width.value = nextWidth
  const row = Math.min(Math.floor(anchor / columns.value) + (saved?.fraction ?? 0), lastTopRow.value)
  scrollTop.value = row * pitch.value
  await nextTick()
  el.scrollTop = scrollTop.value
}
// The heading tracks the available width without reacting to changes in grid height.
const observer = new ResizeObserver(measure)
onMounted(() => {
  measure()
  observer.observe(heading.value!)
})
onBeforeUnmount(() => {
  observer.disconnect()
  if (!width.value) return
  const row = Math.max(0, strip.value!.scrollTop / pitch.value)
  positions.save(entry, {page:Math.floor(row) * columns.value, fraction:row % 1})
})
</script>

<template>
  <section aria-label="内页预览">
    <div ref="heading" class="preview-header">
      <h2>内页预览</h2>
      <span v-if="width">{{start}}<template v-if="start !== end">–{{end}}</template> / {{count}}</span>
    </div>
    <div ref="strip" class="preview-strip" :tabindex="lastTopRow ? 0 : undefined"
      :style="{height:width ? gridHeight(Math.min(rows, visibleRows))+'px' : undefined}" @scroll.passive="scroll">
      <div v-if="width" class="preview-rows" :style="{
        height:gridHeight(rows)+'px', paddingTop:renderRow * pitch+'px',
        gridTemplateColumns:`repeat(${columns}, minmax(0, 1fr))`, gridAutoRows:rowHeight+'px', gap:gap+'px'
      }">
        <PageThumbnail v-for="page in pages" :key="url(page)" :src="url(page)" :page="page" @select="emit('select',page)"/>
      </div>
    </div>
  </section>
</template>

<style scoped>
.preview-header {display:flex;align-items:center;justify-content:space-between;margin-bottom:12px}
.preview-header span {font-size:13px;font-variant-numeric:tabular-nums;color:var(--text-secondary)}
.preview-strip {overflow-y:auto;scrollbar-gutter:stable;overflow-anchor:none}
.preview-rows {display:grid;align-content:start;box-sizing:border-box}
.preview-strip button {
  display:block;
  position:relative;
  width:100%;
  min-width:0;
  padding:0;
  overflow:hidden;
  min-height:0;
  background:#090a0d;
  border-radius:var(--radius-md);
}
.preview-strip button:hover {border-color:var(--accent)}
.preview-strip button:focus-visible {outline-offset:-3px}
@media (hover:hover) and (prefers-reduced-motion:no-preference) {
  .preview-strip button:hover :deep(img) {transform:scale(1.025)}
  .preview-strip :deep(img) {transition:transform .16s var(--ease-out)}
}
.preview-strip :deep(img), .preview-strip :deep(.retry), .preview-strip :deep(.waiting) {height:100%}
.preview-strip :deep(.page-number) {
  position:absolute;
  left:6px;
  bottom:6px;
  padding:2px 7px;
  font-size:12px;
  font-variant-numeric:tabular-nums;
  color:white;
  border-radius:5px;
  background:rgba(8,10,15,.78);
}
</style>
