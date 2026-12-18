<script setup lang="ts">
import {ref, watch} from 'vue'
import {taskStatus} from './library'
import {user} from './session'

const props = defineProps<{active:boolean; fallback:string}>()
const emptyShelfScanning = ref(false)
watch(() => props.active ? user.value : undefined, async (owner, _, onCleanup) => {
  emptyShelfScanning.value = false
  if (!owner?.admin) return
  const controller = new AbortController()
  let timer: ReturnType<typeof setTimeout> | undefined
  let fetching = false
  document.addEventListener('visibilitychange', refresh)
  onCleanup(() => {
    document.removeEventListener('visibilitychange', refresh)
    controller.abort()
    clearTimeout(timer)
  })
  async function refresh() {
    clearTimeout(timer)
    if (document.hidden || fetching) return
    fetching = true
    try {
      const task = await taskStatus({signal:controller.signal, retryTransient:true})
      if (!controller.signal.aborted) emptyShelfScanning.value = task?.state === 'running'
    } catch {
      // A transient failure does not end a known scan.
    } finally {
      fetching = false
      if (!controller.signal.aborted && !document.hidden && emptyShelfScanning.value) timer = setTimeout(refresh, 3000)
    }
  }
  await refresh()
}, {immediate:true})
</script>

<template>
  <p v-if="active && emptyShelfScanning">正在扫描书库 · <RouterLink to="/tasks">查看扫描进度</RouterLink></p>
  <p v-else>{{fallback}}</p>
</template>
