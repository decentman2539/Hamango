<script setup lang="ts">
import {computed, onMounted, onUnmounted, ref, watch} from 'vue'
import {Folder} from '@lucide/vue'
import {completedScan, coverURL, seriesCoverURL, type LibrarySource} from './library'
import {loadSeriesPage, randomSeriesSort, type SeriesCard} from './shelfPages'
import {user} from './session'

const props = defineProps<{library:LibrarySource}>()
const frame = ref<HTMLElement>()
const visible = ref(false)
const motion = matchMedia('(prefers-reduced-motion: reduce)')
const paused = ref(false)
const active = computed(() => visible.value && !paused.value)
const slides = ref<SeriesCard[]>([])
const current = ref(0)
const requested = ref(0)
const ready = ref(0)
let observer: IntersectionObserver
function visibility() { paused.value = document.hidden || motion.matches }
onMounted(() => {
  observer = new IntersectionObserver(([entry]) => { visible.value = !!entry?.isIntersecting })
  observer.observe(frame.value!)
  visibility()
  document.addEventListener('visibilitychange', visibility)
  motion.addEventListener('change', visibility)
})
onUnmounted(() => {
  observer.disconnect()
  document.removeEventListener('visibilitychange', visibility)
  motion.removeEventListener('change', visibility)
})

watch([() => props.library.id, () => user.value?.id, completedScan, visible], async ([library, owner, scan, shown], previous, cleanup) => {
  if (library !== previous[0] || owner !== previous[1] || scan !== previous[2]) {
    slides.value = []
    current.value = ready.value = requested.value = 0
  }
  if (!shown || !owner || slides.value.length) return
  const controller = new AbortController()
  cleanup(() => controller.abort())
  const params = new URLSearchParams({library, mixed:'true', pageSize:'6', sort: randomSeriesSort()})
  try {
    const page = await loadSeriesPage(owner, params.toString(), controller.signal)
    if (!controller.signal.aborted) slides.value = page.items
  } catch { /* An empty or inaccessible shelf keeps its folder icon. */ }
})

watch([active, () => slides.value.length], ([playing, count], _, cleanup) => {
  if (!playing || count < 2) return
  const timer = setInterval(() => {
    const next = (current.value + 1) % count
    if (next <= ready.value) current.value = next
    else requested.value = next
  }, 7000 + Math.random()*2500)
  cleanup(() => clearInterval(timer))
})
// Keep the old cover visible until the incoming image can actually fade in.
function showSlide(index:number) {
  if (index !== requested.value) return
  ready.value = index
  if (active.value) current.value = index
}
function removeSlide(index:number) {
  slides.value.splice(index, 1)
  if (current.value >= slides.value.length) current.value = 0
  if (requested.value >= slides.value.length) requested.value = ready.value
}
</script>

<template>
  <span ref="frame" class="library-cover" aria-hidden="true">
    <Folder v-if="!slides.length" :size="22"/>
    <img v-for="(s,i) in slides.slice(0, requested+1)" :key="s.bookId || s.series"
      :src="s.bookId ? coverURL({id:s.bookId, modified:s.modified}) : seriesCoverURL(library.id,s.series)"
      :class="{current:i===current}" alt="" fetchpriority="low" @load="showSlide(i)" @error="removeSlide(i)">
  </span>
</template>

<style scoped>
.library-cover {position:relative; display:grid; place-items:center; flex:none; width:60px; aspect-ratio:2/3; overflow:hidden;
  background:var(--accent-soft); color:var(--accent-hover); border-radius:6px}
img {position:absolute; inset:0; width:100%; height:100%; object-fit:cover; opacity:0}
.current {opacity:1}
@media (prefers-reduced-motion:no-preference) {img {transition:opacity 1.8s ease-in-out}}
@media (max-width:420px) {.library-cover {width:46px}}
</style>
