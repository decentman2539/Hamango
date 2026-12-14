<script setup lang="ts">
import LoadingIndicator from './LoadingIndicator.vue'
import {ref, watch} from 'vue'
import {renderedImage} from './renderedImage'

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
    url = await renderedImage(src, controller.signal)
    if (controller.signal.aborted) return URL.revokeObjectURL(url)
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
  <LoadingIndicator v-else-if="slow" immediate :label="'正在加载'+alt"/>
</template>
