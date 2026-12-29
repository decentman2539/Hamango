<script setup lang="ts">
import {computed, ref, watch} from 'vue'
import {catalogCheck, libraryScanID, processingPages, scanning, scanStateLabels, shelfScanning, taskProgress, taskStatus, trackLibraryScan, type TaskStatus} from './library'
import {user} from './session'

const props = defineProps<{library:string; empty:boolean; filtered:boolean; fallback:string}>()
const task = ref<TaskStatus>()
const unavailable = ref(false)
const allEmpty = computed(() => !props.library && props.empty && !props.filtered)
const manual = computed(() => allEmpty.value && scanning.value)
const running = computed(() => manual.value || shelfScanning.value || task.value?.state === 'running')
const notice = computed(() => {
  if (unavailable.value) return '暂时无法读取扫描进度'
  if (task.value && task.value.state !== 'running') return '本次扫描' + scanStateLabels[task.value.state]
  if (!running.value) return ''
  return task.value?.progress ? taskProgress(task.value.progress, !!props.library) : '正在扫描书库'
})

// The first lookup is immediate. Subsequent updates share the visible
// catalog check; manual scans already have their own job watcher.
watch([() => props.library, allEmpty, user, manual], ([library,all,owner,manual], _, cleanup) => {
  task.value = undefined
  unavailable.value = false
  if (!owner?.admin || manual) return
  const id = library ? libraryScanID(library) : undefined
  if (!all && !id) return
  const controller = new AbortController()
  const {signal} = controller
  let fetching = false
  shelfScanning.value = !!id
  const stop = watch(catalogCheck, refresh)
  cleanup(() => {
    stop()
    controller.abort()
    shelfScanning.value = false
  })
  async function refresh() {
    if (document.hidden || fetching || signal.aborted) return
    fetching = true
    try {
      const result = await taskStatus({id, signal, retryTransient:all})
      if (signal.aborted) return
      unavailable.value = false
      shelfScanning.value = id ? result?.state === 'running' && !processingPages(result.progress) : !!result?.scanRunning
      if (id && result?.state !== 'done') task.value = result
      else task.value = undefined
      if (!running.value) {
        stop()
        if (id) trackLibraryScan(library)
      }
    } catch {
      if (!signal.aborted) unavailable.value = true
    } finally {
      fetching = false
    }
  }
  void refresh()
}, {immediate:true})
</script>

<template>
  <p v-if="notice" class="scan-status" role="status">
    <span>{{ notice }}</span>
    <RouterLink to="/tasks">{{ running && !unavailable ? '查看扫描进度' : '查看后台任务' }}</RouterLink>
  </p>
  <p v-if="empty && (!notice || filtered)">{{ library && !filtered ? '书库中暂无漫画' : fallback }}</p>
</template>

<style scoped>
.scan-status {display:flex; flex-wrap:wrap; gap:4px 12px; margin:0 0 12px; font-size:13px;
  color:var(--text-secondary); font-variant-numeric:tabular-nums; overflow-wrap:anywhere}
.scan-status a {color:var(--accent-hover)}
</style>
