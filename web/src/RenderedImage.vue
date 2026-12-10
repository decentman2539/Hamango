<script setup lang="ts">
import {ref, watch} from 'vue'

const props = defineProps<{src: string; alt: string}>()
const emit = defineEmits<{load: []; error: []}>()
const imageURL = ref('')
const slow = ref(false)

watch(() => props.src, async (src, _, cleanup) => {
  const controller = new AbortController()
  slow.value = false
  const timer = window.setTimeout(() => { slow.value = true }, 400)
  let url = ''
  cleanup(() => {
    window.clearTimeout(timer)
    controller.abort()
    if (url) URL.revokeObjectURL(url)
  })
  imageURL.value = ''
  try {
    const response = await fetch(src, {signal: controller.signal})
    if (!response.ok) throw Error()
    const image = await response.blob()
    if (controller.signal.aborted) return
    url = URL.createObjectURL(image)
    imageURL.value = url
  } catch {
    if (!controller.signal.aborted) emit('error')
  } finally {
    window.clearTimeout(timer)
  }
}, {immediate: true})
</script>

<template>
  <img v-if="imageURL" :src="imageURL" :alt="alt" @load="emit('load')" @error="emit('error')">
  <span v-else-if="slow" role="status" class="render-status">正在加载{{ alt }}</span>
</template>
