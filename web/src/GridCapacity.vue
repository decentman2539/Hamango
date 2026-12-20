<script setup lang="ts">
import {onBeforeUnmount, onMounted, ref, watch} from 'vue'
import SortNote from './SortNote.vue'
import {useRoute, useRouter} from 'vue-router'

const props = defineProps<{page:number; ready:boolean; paused?:boolean; sort?:string; history?:boolean}>()
const size = defineModel<number>({required:true})
const route = useRoute(), router = useRouter()
const grid = ref<HTMLElement>(), card = ref<HTMLElement>()
let timer:number | undefined

function measure() {
  if (!grid.value || !card.value || props.paused || (size.value && !props.ready)) return
  const style = getComputedStyle(grid.value)
  const columns = style.gridTemplateColumns.split(' ').length
  const gap = parseFloat(style.rowGap)
  const box = card.value.getBoundingClientRect()
  // Measure from the unscrolled top, even when the toolbar is sticky.
  const height = document.documentElement.clientHeight - (box.top + window.scrollY)
  const rows = Math.floor((height + gap) / (box.height + gap))
  const next = Math.max(25, Math.min(512, columns * rows))
  if (next === size.value) return
  const page = size.value ? Math.floor((props.page - 1) * size.value / next) + 1 : props.page
  if (page === props.page) {
    size.value = next
    return
  }
  // Publish both changes in one Vue update: never fetch the old page at the new size.
  const target = router.resolve({query:{...route.query,page:page > 1 ? String(page) : undefined}})
  const stop = watch(() => route.fullPath, path => {
    if (path === target.fullPath) size.value = next
  }, {flush:'sync',once:true})
  router.replace(target.fullPath).finally(stop)
}
function schedule() {
  clearTimeout(timer)
  timer = window.setTimeout(measure, 150)
}
const observer = new ResizeObserver(schedule)
onMounted(() => {
  measure()
  observer.observe(grid.value!)
  observer.observe(card.value!)
  window.addEventListener('resize', schedule)
})
watch(() => [props.ready, props.paused], schedule)
onBeforeUnmount(() => {
  observer.disconnect()
  window.removeEventListener('resize', schedule)
  clearTimeout(timer)
})
</script>

<template>
  <!-- Use the same grid and card geometry before data arrives and on sparse last pages. -->
  <div class="grid-measure" aria-hidden="true">
    <div ref="grid" class="grid-probe" :class="{'history-grid-probe':history}">
      <div ref="card" class="card-probe">
        <img alt="">
        <strong><br><br></strong>
        <small><br></small>
        <SortNote v-if="sort" :sort="sort"/>
      </div>
    </div>
  </div>
</template>

<style scoped>
.grid-measure {height:0; overflow:hidden; visibility:hidden}
.history-grid-probe {margin-top:0}
</style>
