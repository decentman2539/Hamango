<script setup lang="ts">
import {ref, watch} from 'vue'
import {taskHistory} from './library'
import {user} from './session'

const props = defineProps<{active:boolean; fallback:string}>()
const emptyShelfScanning = ref(false)
watch(() => props.active ? user.value : undefined, async (owner, _, onCleanup) => {
  emptyShelfScanning.value = false
  if (!owner) return
  const controller = new AbortController()
  let timer: ReturnType<typeof setTimeout> | undefined
  onCleanup(() => {
    controller.abort()
    clearTimeout(timer)
  })
  async function refresh() {
    const tasks = await taskHistory({signal:controller.signal, retryTransient:true}).catch(() => undefined)
    if (controller.signal.aborted) return
    if (tasks) emptyShelfScanning.value = tasks.items.some(task => task.state === 'running')
    if (emptyShelfScanning.value) timer = setTimeout(refresh, 3000)
  }
  await refresh()
}, {immediate:true})
</script>

<template>
  <p v-if="active && emptyShelfScanning">正在扫描书库 · <RouterLink to="/tasks">查看扫描进度</RouterLink></p>
  <p v-else>{{fallback}}</p>
</template>
