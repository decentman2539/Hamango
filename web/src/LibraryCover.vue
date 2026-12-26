<script setup lang="ts">
import {computed, onMounted, onUnmounted, ref, watch} from 'vue'
import {Folder} from '@lucide/vue'
import {completedScan, coverURL, seriesCoverURL, type LibrarySource} from './library'
import {loadSeriesPage, randomSeriesSort, seriesCounts, type SeriesCard} from './shelfPages'
import {user} from './session'

const props = defineProps<{library:LibrarySource}>()
const frame = ref<HTMLElement>()
const visible = ref(false)
const motion = matchMedia('(prefers-reduced-motion: reduce)')
const paused = ref(false)
const active = computed(() => visible.value && !paused.value)
const slides = ref<SeriesCard[]>([])
const counts = ref('')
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
    counts.value = ''
    current.value = ready.value = requested.value = 0
  }
  if (!shown || !owner || slides.value.length) return
  const controller = new AbortController()
  cleanup(() => controller.abort())
  const params = new URLSearchParams({library, mixed:'true', pageSize:'6', sort: randomSeriesSort()})
  try {
    const page = await loadSeriesPage(owner, params.toString(), controller.signal)
    if (controller.signal.aborted) return
    slides.value = page.items
    counts.value = seriesCounts(page) || '空书库'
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
  <div ref="frame" class="library-summary">
    <span class="library-cover" aria-hidden="true">
      <Folder v-if="!slides.length" :size="24"/>
      <img v-for="(s,i) in slides.slice(0, requested+1)" :key="s.bookId || s.series"
        :src="s.bookId ? coverURL({id:s.bookId, modified:s.modified}) : seriesCoverURL(library.id,s.series)"
        :class="{current:i===current}" alt="" fetchpriority="low" @load="showSlide(i)" @error="removeSlide(i)">
    </span>
    <slot :counts="counts"/>
  </div>
</template>

<style scoped>
.library-summary {display:flex; align-items:center; gap:18px}
.library-cover {position:relative; display:grid; place-items:center; flex:none; width:72px; aspect-ratio:2/3; overflow:hidden;
  background:var(--accent-soft); color:var(--accent-hover); border-radius:4px 7px 7px 4px;
  box-shadow:0 3px 9px var(--panel-shadow)}
.library-cover::after {content:""; position:absolute; inset:0; border-radius:inherit; border:1px solid var(--border-subtle);
  background:linear-gradient(to right,#0002,transparent 3px,#fff3 4px,#0002 5px,transparent 7px)}
img {position:absolute; inset:0; width:100%; height:100%; object-fit:cover; opacity:0}
.current {opacity:1}
@media (prefers-reduced-motion:no-preference) {img {transition:opacity 1.8s ease-in-out}}
@media (max-width:420px) {
  .library-summary {gap:14px}
  .library-cover {width:64px}
}
</style>
