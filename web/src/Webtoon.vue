<script setup lang="ts">
import {computed, nextTick, onMounted, onBeforeUnmount, reactive, ref, watch} from 'vue'
import RenderedImage from './RenderedImage.vue'
import {vCancelImage} from './cancelImage'

const props = defineProps<{sizes: ({width:number; height:number} | undefined)[]; page:number; url:(page:number)=>string; pdf:boolean; limited:boolean; scale:'width'|'original'; gap:number; sidePadding:number}>()
const stripWidth = computed(() => {
  const fraction = (100 - 2 * props.sidePadding) / 100
  return `calc(min(${100 - 2 * props.sidePadding}%, ${880 * fraction}px) * var(--page-zoom))`
})
const emit = defineEmits<{position:[number]; viewed:[number]}>()
const strip = ref<HTMLElement>()
const nearby = reactive(new Set<number>())
const loaded = reactive(new Set<number>())
const failed = reactive(new Set<number>())
let stage: HTMLElement | null | undefined
let observer: IntersectionObserver | undefined
let resizeObserver: ResizeObserver | undefined
let current = 0
let saved = 0
let frame = 0
let width = 0
let readingInset = 0
let pageFraction = 0

function sample() {
  if (!stage || !strip.value || strip.value.clientWidth !== width) return
  if (readingInset !== Math.min(72, stage.clientHeight / 4)) return
  const pages = strip.value.children
  const line = stage.getBoundingClientRect().top + readingInset
  let low = 0, high = stage.scrollTop <= 0 ? 0 : pages.length - 1
  while (low < high) {
    const middle = (low + high) >>> 1
    if (pages[middle]!.getBoundingClientRect().bottom <= line) low = middle + 1
    else high = middle
  }
  const bounds = pages[low]!.getBoundingClientRect()
  pageFraction = Math.min(0.999, Math.max(0, (line - bounds.top) / bounds.height))
  const page = low + 1
  if (page !== current) {
    current = page
    emit('position', page)
  }
  if (loaded.has(page) && page !== saved) {
    saved = page
    emit('viewed', page)
  }
}
function scroll() {
  cancelAnimationFrame(frame)
  frame = requestAnimationFrame(sample)
}
function jump(page:number, fraction?:number) {
  const target = strip.value?.children[page - 1]
  if (!target || !stage) return
  const bounds = target.getBoundingClientRect()
  const inset = Math.min(72, stage.clientHeight / 4)
  // Keep the reading line inside short pages when jumping to them.
  const anchor = fraction === undefined ? Math.min(inset, bounds.height / 2) : bounds.height * fraction
  const offset = anchor - inset
  stage.scrollTop += bounds.top - stage.getBoundingClientRect().top + offset
  sample()
}
function fitEndPadding() {
  const lastPage = strip.value?.lastElementChild
  if (!stage || !strip.value || !lastPage) return
  const height = lastPage.getBoundingClientRect().height
  const inset = Math.min(72, stage.clientHeight / 4)
  const anchor = Math.min(inset, height / 2)
  strip.value.style.paddingBottom = `${Math.max(0, stage.clientHeight - height - inset + anchor)}px`
}
// The zoom gesture already restored its own anchor. Accept the new geometry
// before ResizeObserver tries to restore the old reading line as well.
function zoomed() {
  if (!stage || !strip.value) return
  width = strip.value.clientWidth
  readingInset = Math.min(72, stage.clientHeight / 4)
  fitEndPadding()
  sample()
}
function ready(page:number) {
  loaded.add(page)
  sample()
}
function stripImage(event: Event, page: number) {
  const image = event.currentTarget as HTMLImageElement
  if (!image.isConnected || image.getAttribute('src') !== props.url(page)) return
  if (event.type === 'error') failed.add(page)
  else ready(page)
}
// Filling in pages above the viewport can move the reading line by many
// screens. Measure before Vue patches the placeholders, then correct only
// the remaining shift (the browser may already have anchored the page).
watch(() => props.sizes, async (next, before) => {
  const page = current
  const target = strip.value?.children[page-1]
  if (!stage || !target) return
  const top = target.getBoundingClientRect().top
  await nextTick()
  if (!stage || current !== page || !target.isConnected) return
  fitEndPadding()
  if (!before[page-1] && next[page-1]) jump(page)
  else stage.scrollTop += target.getBoundingClientRect().top - top
})
watch([() => props.scale, () => props.gap], () => {
  fitEndPadding()
  jump(current, pageFraction)
}, {flush:'post'})
function observePages() {
  if (!stage || !strip.value) return
  observer?.disconnect()
  observer = new IntersectionObserver(entries => {
    for (const entry of entries) {
      const page = Number((entry.target as HTMLElement).dataset.page)
      if (entry.isIntersecting) nearby.add(page)
      else {
        nearby.delete(page)
        loaded.delete(page)
      }
    }
  }, {root:stage, rootMargin:props.limited ? '0px' : '450px 0px'})
  for (const element of Array.from(strip.value.children)) observer.observe(element)
}
watch(() => props.limited, observePages)
watch(() => props.url(1), () => {
  loaded.clear()
  failed.clear()
})
onMounted(() => {
  stage = strip.value?.parentElement
  if (!stage || !strip.value) return
  width = strip.value.clientWidth
  readingInset = Math.min(72, stage.clientHeight / 4)
  fitEndPadding()
  stage.scrollLeft = (stage.scrollWidth - stage.clientWidth)/2
  jump(props.page)
  observePages()
  resizeObserver = new ResizeObserver(() => {
    fitEndPadding()
    const nextWidth = strip.value?.clientWidth
    if (!stage || !nextWidth) return
    const nextInset = Math.min(72, stage.clientHeight / 4)
    if (nextWidth === width && nextInset === readingInset) return
    width = nextWidth
    readingInset = nextInset
    jump(current, pageFraction)
  })
  resizeObserver.observe(strip.value)
  resizeObserver.observe(stage)
  stage.addEventListener('scroll', scroll, {passive:true})
})
onBeforeUnmount(() => {
  observer?.disconnect()
  resizeObserver?.disconnect()
  stage?.removeEventListener('scroll', scroll)
  cancelAnimationFrame(frame)
})
defineExpose({jump, sample, zoomed})
</script>

<template>
  <div ref="strip" class="webtoon" :style="{'--page-gap': `${gap}px`, width: stripWidth}">
    <div v-for="(size, i) in sizes" :key="i" :data-page="i+1" class="strip-page"
      :class="{current:i+1===page}"
      :style="{maxWidth: scale === 'original' && size && size.width > 0 ? `calc(${size.width}px * var(--page-zoom))` : undefined, aspectRatio: size && size.width > 0 && size.height > 0 ? `${size.width} / ${size.height}` : '2 / 3'}">
      <template v-if="size && nearby.has(i+1)">
        <div v-if="failed.has(i+1)" class="strip-error" @click.stop>
          <p role="alert">无法读取第 {{i+1}} 页</p>
          <button @click="failed.delete(i+1)">重新加载本页</button>
        </div>
        <RenderedImage v-else-if="pdf" :src="url(i+1)" :alt="`第 ${i+1} 页`" @load="ready(i+1)" @error="failed.add(i+1)"/>
        <img v-else v-cancel-image draggable="false" :key="url(i+1)" :src="url(i+1)" :fetchpriority="i+1 === page ? 'high' : 'auto'" :alt="`第 ${i+1} 页`" @load="stripImage($event,i+1)" @error="stripImage($event,i+1)">
      </template>
    </div>
  </div>
</template>

<style scoped>
.webtoon{margin:auto}
.strip-page{position:relative;width:100%;margin-inline:auto}
.strip-page:not(:last-child){margin-bottom:var(--page-gap)}
.strip-page :deep(img){display:block;width:100%;height:100%;position:absolute;object-fit:contain}
.strip-error{position:absolute;inset:0;display:flex;flex-direction:column;align-items:center;justify-content:center}
</style>
