<script setup lang="ts">
import {onBeforeUnmount, onMounted, ref} from 'vue'
import {X} from '@lucide/vue'

defineProps<{title: string; busy?: boolean}>()
defineEmits<{dismiss: []}>()
const dialog = ref<HTMLDialogElement>()
onMounted(() => dialog.value?.showModal())
onBeforeUnmount(() => dialog.value?.close())
</script>

<template>
  <dialog ref="dialog" :aria-label="title" @cancel.prevent="!busy && $emit('dismiss')" @click.self="!busy && $emit('dismiss')">
    <div>
      <header>
        <h2><slot name="title">{{ title }}</slot></h2>
        <button type="button" aria-label="关闭" :disabled="busy" @click="$emit('dismiss')"><X :size="18" aria-hidden="true"/></button>
      </header>
      <slot/>
    </div>
  </dialog>
</template>

<style scoped>
dialog {
  width: min(460px, calc(100% - 32px));
  max-height: calc(100dvh - 32px);
  padding: 0;
  color: var(--text-primary);
  overflow-wrap: anywhere;
  background: var(--bg-surface);
  border: 1px solid var(--border-strong);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-lg);
}
dialog::backdrop { background: rgb(0 0 0 / 65%); backdrop-filter: blur(6px); }
header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 12px 18px;
  border-bottom: 1px solid var(--border-subtle);
}
h2 { margin: 0; font-size: 16px; }
button { flex: none; width: 36px; height: 36px; padding: 0; background: transparent; border: 0; }
</style>
