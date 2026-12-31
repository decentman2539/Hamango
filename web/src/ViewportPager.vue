<script setup lang="ts">
import {nextTick, onBeforeUnmount, onMounted, ref, watch} from 'vue'

const props = defineProps<{hasMore:boolean; loading?:boolean; generation?:string|number}>()
const emit = defineEmits<{load:[]}>()
const anchor = ref<HTMLElement>()
let observer: IntersectionObserver | undefined
let frame = 0
let retryTimer: number | undefined
let attempts = 0
let visible = false

function observe() {
  if (!anchor.value || !props.hasMore || props.loading) return
  // IntersectionObserver also covers a short final page: the anchor is already
  // visible and the next page is requested until the viewport has content.
  observer?.observe(anchor.value)
}
function clearRetry() {
  if (retryTimer !== undefined) {
    clearTimeout(retryTimer)
    retryTimer = undefined
  }
}
function resetRetry() {
  attempts = 0
  clearRetry()
}
function forceObserve() {
  observer?.disconnect()
  observe()
}
function retryIfStillVisible() {
  retryTimer = undefined
  if (!visible || !props.hasMore) return
  if (attempts >= 3) return
  if (props.loading) {
    retryTimer = window.setTimeout(retryIfStillVisible, 750)
    return
  }
  forceObserve()
}
function request(entries: IntersectionObserverEntry[]) {
  visible = entries.some(entry => entry.isIntersecting)
  if (!visible) {
    resetRetry()
    return
  }
  if (props.hasMore && !props.loading && attempts < 3) {
    attempts++
    emit('load')
    clearRetry()
    retryTimer = window.setTimeout(retryIfStillVisible, 750)
  }
}
onMounted(() => {
  observer = new IntersectionObserver(request, {root:null, rootMargin:'0px', threshold:0})
  observe()
})
watch(() => [props.hasMore, props.generation], async () => {
  resetRetry()
  observer?.disconnect()
  if (frame) cancelAnimationFrame(frame)
  await nextTick()
  frame = requestAnimationFrame(observe)
})
watch(() => props.loading, loading => {
  if (!loading && visible && props.hasMore && retryTimer === undefined) {
    retryTimer = window.setTimeout(retryIfStillVisible, 750)
  }
})
onBeforeUnmount(() => {
  observer?.disconnect()
  if (frame) cancelAnimationFrame(frame)
  clearRetry()
})
</script>

<template>
  <div ref="anchor" class="viewport-pager" aria-hidden="true"></div>
</template>

<style scoped>
.viewport-pager {height:1px; width:100%; pointer-events:none}
</style>
