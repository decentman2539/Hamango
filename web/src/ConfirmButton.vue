<script setup lang="ts">
import {ref, watch} from 'vue'

const props = defineProps<{confirm:string; disabled?:boolean}>()
const emit = defineEmits<{confirm:[]}>()
const button = ref<HTMLButtonElement>()
const armed = ref(false)
function reset() { armed.value = false }
function preventRepeat(event:KeyboardEvent) {
  if (event.repeat) event.preventDefault()
}
function activate() {
  if (!armed.value) { armed.value = true; return }
  reset()
  emit('confirm')
}
watch(() => props.disabled, reset)
watch(armed, (value, _, cleanup) => {
  if (!value) return
  const timer = setTimeout(reset, 5000)
  function outside(event:PointerEvent) {
    if (!button.value?.contains(event.target as Node)) reset()
  }
  document.addEventListener('pointerdown', outside, true)
  window.addEventListener('blur', reset)
  cleanup(() => {
    clearTimeout(timer)
    document.removeEventListener('pointerdown', outside, true)
    window.removeEventListener('blur', reset)
  })
})
</script>

<template>
  <button ref="button" type="button" :disabled="disabled" :class="{armed}"
    @click="activate" @blur="reset" @keydown.esc.stop="reset" @keydown.enter="preventRepeat">
    <template v-if="armed">{{ confirm }}</template>
    <slot v-else/>
  </button>
</template>

<style scoped>
button.armed, button.armed:hover:not(:disabled) {color:var(--text-primary); background:var(--accent-soft); border:1px solid var(--accent); white-space:nowrap}
</style>
