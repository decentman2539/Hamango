<script setup lang="ts">
import {computed, onMounted, onUnmounted, ref} from 'vue'
import {ChevronLeft, ChevronRight, LayoutGrid} from '@lucide/vue'
import PageExplorer from './PageExplorer.vue'
import PageThumbnail from './PageThumbnail.vue'

const props = defineProps<{count:number; url:(page:number) => string}>()
const emit = defineEmits<{select:[page:number]}>()
const strip = ref<HTMLElement>()
const columns = ref(0)
const explorer = ref(false)
// The cover is already visible above. Keep the first visible page in view on resize.
const anchor = ref(2)
const start = computed(() => anchor.value - (anchor.value - 2) % (columns.value || 1))
const end = computed(() => Math.min(props.count, start.value + columns.value - 1))
const pages = computed(() => columns.value ? Array.from({length:end.value - start.value + 1}, (_,i) => start.value + i) : [])
const observer = new ResizeObserver(([entry]) => {
  columns.value = Math.max(2, Math.min(10, Math.floor((entry.contentRect.width + 12) / 144)))
})
onMounted(() => observer.observe(strip.value!))
onUnmounted(() => observer.disconnect())
</script>

<template>
  <section aria-label="内页预览">
    <div class="preview-header">
      <h2>内页预览</h2>
      <span v-if="columns" aria-live="polite">{{start}}<template v-if="start !== end">–{{end}}</template> / {{count}}</span>
      <template v-if="columns && count - 1 > columns">
        <button aria-label="上一组预览" title="上一组预览" :disabled="start === 2" @click="anchor = start - columns"><ChevronLeft/></button>
        <button aria-label="下一组预览" title="下一组预览" :disabled="end === count" @click="anchor = end + 1"><ChevronRight/></button>
      </template>
      <button aria-label="全部页面" title="全部页面" @click="explorer = true"><LayoutGrid/></button>
    </div>
    <div ref="strip" class="preview-strip" :style="{'--columns':columns || 1}">
      <PageThumbnail v-for="page in pages" :key="url(page)" :src="url(page)" :page="page" @select="emit('select',page)"/>
    </div>
    <PageExplorer v-if="explorer" :page="start" :count="count" :url="url" @close="explorer = false" @select="emit('select',$event)"/>
  </section>
</template>

<style scoped>
.preview-header {display:flex;align-items:center;gap:6px;margin-bottom:12px}
.preview-header span {margin-left:auto;margin-right:6px;font-size:13px;font-variant-numeric:tabular-nums;color:var(--text-secondary)}
.preview-header button {width:34px;height:34px;padding:0;flex:none}
.preview-header svg {width:18px;height:18px}
.preview-strip {display:grid;grid-template-columns:repeat(var(--columns),minmax(0,1fr));gap:12px}
.preview-strip button {
  display:block;
  position:relative;
  width:100%;
  min-width:0;
  padding:0;
  overflow:hidden;
  aspect-ratio: 2 / 3;
  background:#090a0d;
  border-radius:var(--radius-md);
}
.preview-strip button:hover {border-color:var(--accent)}
@media (hover:hover) and (prefers-reduced-motion:no-preference) {
  .preview-strip button:hover {transform:translateY(-2px)}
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
@container (max-width: 420px) {
  .preview-header {gap:4px}
  .preview-header span {margin-right:0;font-size:12px}
}
</style>
