<script setup lang="ts">
import {Check, ChevronUp} from '@lucide/vue'

defineProps<{label:string; busy:boolean; saved:boolean; invalid?:boolean; action?:string; pending?:string}>()
defineEmits<{dismiss: []; save: []}>()
</script>

<template>
  <section class="panel" :aria-label="label" @keydown.esc.prevent.stop="!busy && $emit('dismiss')">
    <form @submit.prevent="!busy && !saved && !invalid && $emit('save')">
      <div class="summary">
        <slot name="summary"/>
        <button class="icon-btn" type="button" title="收起" :aria-label="'收起'+label" :disabled="busy" @click="$emit('dismiss')">
          <ChevronUp :size="18" aria-hidden="true"/>
        </button>
      </div>
      <slot/>
      <footer v-if="$slots.hint">
        <div class="hint"><slot name="hint"/></div>
        <slot name="secondary"/>
        <button class="primary" type="submit" :disabled="invalid" :aria-disabled="busy || saved">
          <Check v-if="saved" :size="15" aria-hidden="true"/>
          <span aria-live="polite">{{busy ? pending || '保存中…' : saved ? '已保存' : action || '保存'}}</span>
        </button>
      </footer>
    </form>
  </section>
</template>

<style scoped>
.panel {container-type:inline-size; margin-bottom:16px; background:var(--bg-surface);
  border:1px solid var(--border-subtle); border-radius:var(--radius-md); font-size:14px}
form {padding:12px 18px}
.summary,footer {display:flex; align-items:center; gap:8px}
.summary {color:var(--text-secondary); font-size:13px}
.summary :slotted(strong) {color:var(--text-primary); font-weight:600; font-size:14px}
.summary :slotted(span) {border-left:1px solid var(--border-strong); padding-left:10px; line-height:1.15}
.summary button {margin-left:auto}
:deep(.choices) {display:flex; gap:4px}
:deep(.choices label) {display:block; position:relative; flex:1}
:deep(.choices input) {position:absolute; inset:0; margin:0; width:100%; height:100%; opacity:0; cursor:pointer}
:deep(.choices span) {display:grid; place-items:center; white-space:nowrap; height:38px; border-radius:var(--radius-sm);
  background:var(--bg-input); border:1px solid var(--border-subtle)}
:deep(.choices:not(.week) span) {padding:0 12px}
:deep(.choices input:checked + span) {color:var(--accent-hover); font-weight:600; background:var(--accent-soft); border-color:var(--brand)}
:deep(.choices input:focus-visible + span) {outline:2px solid var(--accent); outline-offset:1px}
footer {justify-content:flex-end; border-top:1px solid var(--border-subtle); padding:10px 0 0}
.hint {margin-right:auto; font-size:12px; line-height:1.6; color:var(--text-secondary)}
footer button,footer :slotted(button) {flex:none; font-size:13px; min-height:34px; padding:5px 12px}
footer .primary {min-width:80px}
footer .primary[aria-disabled=true] {cursor:default; opacity:.75}
@container(max-width:540px) {
  form {padding:10px 12px}
  footer {padding-top:8px; flex-wrap:wrap}
  .hint {width:100%}
}
</style>
