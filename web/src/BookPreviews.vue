<script lang="ts">
import {historyPositions} from './shelfScroll'
const positions = historyPositions<{page:number; fraction:number}>()
</script>
<script setup lang="ts">
import {computed, nextTick, onBeforeUnmount, onMounted, ref} from 'vue'
import {useRoute} from 'vue-router'
import PageThumbnail from './PageThumbnail.vue'
import PreviewRail from './PreviewRail.vue'
import {previewWindow} from './previewWindow'

const props = defineProps<{count:number; webtoon?:boolean; url:(page:number) => string}>()
const emit = defineEmits<{select:[page:number]}>()
const strip = ref<HTMLElement>()
const heading = ref<HTMLElement>()
const gap = 12
const visibleRows = computed(() => props.webtoon ? 2 : 3)
const width = ref(0)
const scrollTop = ref(0)
const entry = positions.key(useRoute().fullPath)
const columns = computed(() => Math.max(2, Math.min(10, Math.floor((width.value + gap) / (props.webtoon ? 176 : 142)))))
const rowHeight = computed(() => Math.round(((width.value + gap) / columns.value - gap) * (props.webtoon ? 2.3 : 1.5)))
const pitch = computed(() => rowHeight.value + gap)
const rows = computed(() => Math.ceil(props.count / columns.value))
const gridHeight = (n:number) => n * pitch.value - gap
const lastTopRow = computed(() => Math.max(0, rows.value - visibleRows.value))

const windowRows = computed(() => previewWindow(props.count,columns.value,pitch.value,gap,scrollTop.value,gridHeight(visibleRows.value)))

function scroll() {
  scrollTop.value = Math.max(0, Math.min(strip.value!.scrollTop, lastTopRow.value * pitch.value))
}
async function measure() {
  const el = strip.value!
  const nextWidth = el.clientWidth
  if (!nextWidth || width.value === nextWidth) return
  const saved = width.value ? undefined : positions.get(entry)
  const anchor = width.value ? windowRows.value.start - 1 : saved?.page ?? 0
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
      <span v-if="width">{{windowRows.start}}<template v-if="windowRows.start !== windowRows.end">–{{windowRows.end}}</template> / {{count}}</span>
    </div>
    <div class="preview-viewport">
      <div ref="strip" class="preview-strip" :tabindex="lastTopRow ? 0 : undefined"
        :style="{height:width ? gridHeight(Math.min(rows, visibleRows))+'px' : undefined}" @scroll.passive="scroll">
        <div v-if="width" class="preview-rows" :style="{
          height:gridHeight(rows)+'px', paddingTop:windowRows.renderRow * pitch+'px',
          gridTemplateColumns:`repeat(${columns}, minmax(0, 1fr))`, gridAutoRows:rowHeight+'px', gap:gap+'px'
        }">
          <PageThumbnail nearby v-for="page in windowRows.pages" :key="url(page)" :src="url(page)" :page="page" @select="emit('select',page)"/>
        </div>
      </div>
      <PreviewRail v-if="width" :target="strip" :top="scrollTop" :viewport="gridHeight(visibleRows)" :content="gridHeight(rows)"
        label="滚动内页预览" :range="windowRows.start+'–'+windowRows.end+' / '+count"/>
    </div>
  </section>
</template>

<style scoped>
.preview-header {display:flex;align-items:center;justify-content:space-between;margin-bottom:12px}
.preview-header span {font-size:13px;font-variant-numeric:tabular-nums;color:var(--text-secondary)}
.preview-strip {
  overflow-y:auto;
  /* Keep fast touch drags inside the preview scroller. Without an explicit
     boundary, mobile browsers can chain the same gesture to the detail page
     when a drag starts in the virtual grid's empty padding. */
  overscroll-behavior:contain;
  touch-action:pan-y;
}
.preview-rows {display:grid;align-content:start;box-sizing:border-box}
.preview-strip button {
  display:block;
  position:relative;
  width:100%;
  min-width:0;
  padding:0;
  overflow:hidden;
  min-height:0;
  touch-action:pan-y;
  user-select:none;
  -webkit-touch-callout:none;
  background:var(--bg-input);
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
