<script setup lang="ts">
import {vImagePlaceholder, vNearbyPreview} from './nearbyCover'
import {computed, onBeforeUnmount, ref} from 'vue'
import {RotateCw} from '@lucide/vue'
import LoadingIndicator from './LoadingIndicator.vue'
import {vCancelImage} from './cancelImage'

const props = defineProps<{page:number; src:string; nearby?:boolean}>()
const emit = defineEmits<{select:[]}>()
const delays = [400, 1500]
const attempt = ref(0)
const thumbnail = computed(() => props.src+(attempt.value?'&retry='+attempt.value:''))
const waiting = ref(false)
const failed = ref(false)
let timer: number | undefined

function retry(event: Event) {
  if (!(event.currentTarget as HTMLImageElement).hasAttribute('src')) return
  if (attempt.value >= delays.length) {
    failed.value = true
    return
  }
  waiting.value = true
  timer = window.setTimeout(() => {
    attempt.value++
    waiting.value = false
  }, delays[attempt.value])
}
function choose() {
  if (!failed.value) return emit('select')
  failed.value = false
  attempt.value = 0
}
onBeforeUnmount(() => window.clearTimeout(timer))
</script>

<template>
  <button @click="choose">
    <span v-if="failed" class="retry"><RotateCw aria-hidden="true" />重新加载</span>
    <span v-else-if="waiting" class="waiting"><LoadingIndicator inline immediate :label="'正在重试第 '+page+' 页'"/></span>
    <img draggable="false" v-image-placeholder v-else v-cancel-image v-nearby-preview
      :src="nearby ? undefined : thumbnail" :data-preview="nearby ? thumbnail : undefined"
      alt="" :loading="nearby?'eager':'lazy'" decoding="async" @error="retry">
    <span class="page-number">第 {{page}} 页</span>
    <slot/>
  </button>
</template>

<style scoped>
img,.retry,.waiting{width:100%;display:block;height:auto;aspect-ratio:auto 2/3;object-fit:contain;background:var(--bg-input);border-radius:4px}
.retry,.waiting{display:grid;place-items:center;align-content:center;gap:6px;color:var(--text-secondary)}
</style>
