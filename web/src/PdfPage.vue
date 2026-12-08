<script setup lang="ts">
import {ref, watch} from 'vue'

const props = defineProps<{src: string; page: number}>()
const emit = defineEmits<{load: []; error: []}>()
const imageURL = ref('')

watch(() => props.src, async (src, _, cleanup) => {
  const controller = new AbortController()
  let url = ''
  cleanup(() => {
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
  }
}, {immediate: true})
</script>

<template>
  <img v-if="imageURL" :src="imageURL" :alt="'第 '+page+' 页'" @load="emit('load')" @error="emit('error')">
</template>
