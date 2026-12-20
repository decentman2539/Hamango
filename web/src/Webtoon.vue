<script setup lang="ts">
import {computed, nextTick, onMounted, onBeforeUnmount, reactive, ref, watch} from 'vue'
import RenderedImage from './RenderedImage.vue'
import {StripWindow} from './stripWindow'
import {vCancelImage} from './cancelImage'

type Size = {width:number; height:number}
const props = defineProps<{sizes: (Size | undefined)[]; webtoon:boolean; page:number; url:(page:number)=>string; pdf:boolean; limited:boolean; scale:'width'|'original'; gap:number; sidePadding:number}>()
// Freeze the initial estimate. A short interlude discovered after a distant
// jump must not resize thousands of unseen pages under the user's finger.
function estimate() {
  if (!props.webtoon) return
  const long = props.sizes.filter((s):s is Size => !!s && s.width>0 && s.height>=2.5*s.width)
  long.sort((a,b)=>a.height/a.width-b.height/b.width)
  return long[Math.floor(long.length/2)]
}
const placeholder = estimate()
function pageStyle(size?:Size) {
  const s = size?.width && size.height>0 ? size : placeholder
  return {
    maxWidth: props.scale==='original' && s ? `calc(${s.width}px * var(--page-zoom))` : undefined,
    aspectRatio: s ? `${s.width} / ${s.height}` : '2 / 3'
  }
}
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
let pendingTop = 0
const layout = new StripWindow()
const timeline = reactive({offset:0, max:0, screen:0, pageAt, seek})

// Use the rendered geometry for both scrub previews and actual scrolling.
// Scrolling and pointer movement need only a binary search.
function pageAt(offset:number) {
  if (!stage || !strip.value || offset<=0) return 1
  return layout.index(strip.value,offset,readingInset)+1
}
function seek(offset:number) {
  if (!stage || !strip.value) return
  pendingTop = 0
  layout.center(strip.value,offset)
  stage.scrollTop = offset-layout.base
  sample()
}
function sample() {
  if (!stage || !strip.value || strip.value.clientWidth !== width) return
  if (readingInset !== Math.min(72, stage.clientHeight / 4)) return
  const offset = layout.base+stage.scrollTop
  const base = layout.base
  layout.center(strip.value,offset)
  if (layout.base!==base) stage.scrollTop=offset-layout.base
  const page = pageAt(offset)
  if (props.webtoon) {
    timeline.screen = stage.clientHeight
    timeline.max = Math.max(0,Math.round(layout.height || stage.scrollHeight)-stage.clientHeight)
    const atEnd = page===props.sizes.length && stage.scrollHeight-stage.clientHeight-stage.scrollTop<=1
    timeline.offset = atEnd ? timeline.max : Math.max(0,Math.min(timeline.max,offset))
  }
  const line = stage.getBoundingClientRect().top + readingInset
  const bounds = strip.value.children[page-1]!.getBoundingClientRect()
  pageFraction = Math.min(0.999, Math.max(0, (line - bounds.top) / bounds.height))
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
  if (!target || !stage || !strip.value) return
  const bounds = target.getBoundingClientRect()
  const inset = Math.min(72, stage.clientHeight / 4)
  // Keep the reading line inside short pages when jumping to them.
  const anchor = fraction === undefined ? Math.min(inset, bounds.height / 2) : bounds.height * fraction
  const offset = anchor - inset
  seek(layout.top(strip.value,page-1)+offset)
  pendingTop = fraction===undefined && !props.sizes[page-1] ? page : 0
}
function fitEndPadding() {
  const lastPage = strip.value?.lastElementChild
  if (!stage || !strip.value || !lastPage) return
  const height = lastPage.getBoundingClientRect().height
  const inset = Math.min(72, stage.clientHeight / 4)
  const anchor = Math.min(inset, height / 2)
  const padding = Math.max(0, stage.clientHeight - height - inset + anchor)
  strip.value.style.paddingBottom = `${padding}px`
  layout.measure(strip.value,props.gap,padding)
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
  const end = page===props.sizes.length && stage.scrollTop>0 && stage.scrollHeight-stage.clientHeight-stage.scrollTop<=1
  const fraction = pageFraction
  await nextTick()
  if (!stage || current !== page || !target.isConnected) return
  fitEndPadding()
  if (end && !pendingTop) seek(layout.height || stage.scrollHeight)
  else if (!before[page-1] && next[page-1]) jump(page, pendingTop===page ? undefined : fraction)
  else {
    stage.scrollTop += target.getBoundingClientRect().top - top
    sample()
  }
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
    if (nextWidth === width && nextInset === readingInset) {
      sample()
      return
    }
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
defineExpose({jump, sample, zoomed, timeline})
</script>

<template>
  <div ref="strip" class="webtoon" :style="{'--page-gap': `${gap}px`, width: stripWidth}">
    <div v-for="(size, i) in sizes" :key="i" :data-page="i+1" class="strip-page"
      :class="{current:i+1===page}"
      :style="pageStyle(size)">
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
.webtoon{margin:auto;position:relative}
.strip-page[data-parked]{position:absolute;bottom:calc(100% + 500px);visibility:hidden}
.strip-page{position:relative;width:100%;margin-inline:auto}
.strip-page:not(:last-child){margin-bottom:var(--page-gap)}
.strip-page :deep(img){display:block;width:100%;height:100%;position:absolute;object-fit:contain}
.strip-error{position:absolute;inset:0;display:flex;flex-direction:column;align-items:center;justify-content:center}
</style>
