<script setup lang="ts">
import {ref, watch} from 'vue'
import {recentTasks} from './library'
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
    const tasks = await recentTasks(false, controller.signal).catch(() => undefined)
    if (controller.signal.aborted) return
    emptyShelfScanning.value = tasks?.some(task => task.state === 'running') ?? false
    if (emptyShelfScanning.value) timer = setTimeout(refresh, 3000)
  }
  await refresh()
}, {immediate:true})
</script>

<template>
  <p v-if="active && emptyShelfScanning">正在扫描书库 · <RouterLink to="/tasks">查看扫描进度</RouterLink></p>
  <p v-else>{{fallback}}</p>
</template>
