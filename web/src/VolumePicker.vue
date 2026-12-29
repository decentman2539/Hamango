<script setup lang="ts">
import LoadingIndicator from './LoadingIndicator.vue'
import {ChevronLeft as PageBack, ChevronRight as PageNext} from '@lucide/vue'
import type {LocationQueryRaw} from 'vue-router'
import {computed, nextTick, ref, watch} from 'vue'
import {cardSubtitles, completedScan, type Book} from './library'

import {loadShelfPage, type ShelfCard} from './shelfPages'
import {user} from './session'

const props = defineProps<{book: Book; position: number; query: LocationQueryRaw}>()
const opened = ref(false)
const page = ref(1)
const total = ref(0)
const loading = ref(false)
const failed = ref(false)
const attempt = ref(0)
const volumes = ref<ShelfCard[]>([])
const subtitles = computed(() => cardSubtitles(volumes.value, () => undefined))
const panel = ref<HTMLElement>()
const rangeSelect = ref<HTMLSelectElement>()
const pageSize = 24

function turnPage(next: number) {
  if (next === 1 || next === Math.ceil(total.value / pageSize)) {
    rangeSelect.value?.focus({preventScroll:true})
  }
  page.value = next
}

function rangeLabel(range: number) {
  const first = (range - 1) * pageSize + 1
  const last = Math.min(range * pageSize, total.value)
  return first === last ? String(first) : first + '–' + last
}

function toggle(event: Event) {
  opened.value = (event.target as HTMLElement).matches(':popover-open')
  if (opened.value) page.value = Math.ceil(props.position / pageSize)
}

watch([opened, page, attempt, completedScan], async ([visible, currentPage], _, cleanup) => {
  if (!visible) return
  const request = new AbortController()
  cleanup(() => request.abort())
  loading.value = true
  failed.value = false
  try {
    const params = new URLSearchParams({
      library: props.book.libraryId,
      series: props.book.series,
      page: String(currentPage)
    })
    if (!user.value) throw Error('无法加载卷册')
    const result = await loadShelfPage(user.value.id, params.toString(), request.signal)
    if (request.signal.aborted) return
    volumes.value = result.items
    total.value = result.total
    const last = Math.max(1, Math.ceil(result.total / pageSize))
    if (currentPage > last) page.value = last
  } catch {
    if (!request.signal.aborted) failed.value = true
  } finally {
    if (!request.signal.aborted) {
      loading.value = false
      await nextTick()
      if (!request.signal.aborted && panel.value?.matches(':popover-open')) {
        panel.value.querySelector('[aria-current="page"]')?.scrollIntoView({block:'nearest'})
      }
    }
  }
})
</script>

<template>
  <button popovertarget="volume-picker" :aria-expanded="opened">选择卷册</button>
  <section ref="panel" id="volume-picker" popover aria-label="系列卷册" @toggle="toggle">
    <p v-if="failed" role="alert">无法加载卷册 <button @click="attempt++">重试</button></p>
    <LoadingIndicator v-else-if="loading" inline label="正在加载卷册"/>
    <ul v-else>
      <li v-for="volume in volumes" :key="volume.id">
        <RouterLink :to="{path:'/book/'+volume.id, query}" @click="panel?.hidePopover()">{{volume.title}}<template v-if="subtitles.get(volume)"> · {{subtitles.get(volume)}}</template></RouterLink>
      </li>
    </ul>
    <div v-if="total > pageSize" class="paging">
      <button :disabled="page===1" @click="turnPage(page - 1)" aria-label="上一页" title="上一页" data-page-step><PageBack :size="19" aria-hidden="true"/></button>
      <select ref="rangeSelect" v-model.number="page" aria-label="卷册范围">
        <option v-for="range in Math.ceil(total/pageSize)" :key="range" :value="range">
          {{ rangeLabel(range) }}
        </option>
      </select>
      <button :disabled="page*pageSize>=total" @click="turnPage(page + 1)" aria-label="下一页" title="下一页" data-page-step><PageNext :size="19" aria-hidden="true"/></button>
    </div>
  </section>
</template>

<style scoped>
button[popovertarget] { anchor-name: --volume-trigger; }
#volume-picker { position: fixed; inset: 122px 12px auto auto; margin: 0; padding: 6px; width: min(250px, 90vw); max-height: 65dvh; overflow: auto; color:var(--text-primary); background:var(--bg-surface); border:1px solid var(--border-strong); border-radius:var(--radius-md); box-shadow:var(--shadow-lg); }
@supports (position-anchor: --volume-trigger) {
  #volume-picker { position-anchor: --volume-trigger; inset: anchor(bottom) anchor(right) auto auto; }
}
ul { list-style: none; padding: 0; margin: 0; }
a { display: block; padding: 6px 12px; overflow-wrap: anywhere; }
a[aria-current=page] { color:var(--accent); background:var(--accent-soft); }
.paging select {min-width:0;max-width:44%;padding:6px}
.paging button {padding:7px}
.paging { display: flex; align-items: center; justify-content: space-between; padding: 4px; }
@media(pointer:coarse) { a {padding-block:9px} }
</style>
