<script setup lang="ts">
import {vImagePlaceholder} from './nearbyCover'
import {onBeforeUnmount, ref} from 'vue'
import {RotateCw} from '@lucide/vue'
import LoadingIndicator from './LoadingIndicator.vue'
import {vCancelImage} from './cancelImage'

defineProps<{page:number; src:string}>()
const emit = defineEmits<{select:[]}>()
const delays = [400, 1500]
const attempt = ref(0)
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
    <img draggable="false" v-image-placeholder v-else v-cancel-image :src="src+'&thumbnail=1'+(attempt?'&retry='+attempt:'')" alt="" loading="lazy" decoding="async" @error="retry">
    <span class="page-number">第 {{page}} 页</span>
    <slot/>
  </button>
</template>

<style scoped>
img,.retry,.waiting{width:100%;display:block;height:auto;aspect-ratio:auto 2/3;object-fit:contain;background:#090a0d;border-radius:4px}
.retry,.waiting{display:grid;place-items:center;align-content:center;gap:6px;color:#adb4c1}
</style>
