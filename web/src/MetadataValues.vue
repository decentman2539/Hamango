<script setup lang="ts">
import {ref} from 'vue'
import {X} from '@lucide/vue'

defineProps<{label:string}>()
const values = defineModel<string[] | null>({required:true})
const pending = ref('')
function append() {
  const value = pending.value.trim()
  if (value && !values.value?.includes(value)) values.value = [...(values.value ?? []),value]
  pending.value = ''
}
function confirm(event:KeyboardEvent) {
  if (event.isComposing) return
  event.preventDefault()
  append()
}
</script>

<template>
  <div class="value-field">
    <span>{{label}}</span>
    <div class="values">
      <button v-for="(value,i) in values" :key="value" type="button" :title="'移除 '+value" :aria-label="'移除 '+value"
        @click="values=values?.filter((_,index)=>index!==i) ?? []">
        <span>{{value}}</span><X :size="14" aria-hidden="true"/>
      </button>
      <input v-model="pending" :aria-label="label" @keydown.enter="confirm" @blur="append">
    </div>
  </div>
</template>

<style scoped>
.value-field {display:grid;grid-template-columns:minmax(0,1fr);gap:5px;min-width:0}
.values {display:flex;align-items:center;gap:4px;overflow-x:auto;scrollbar-width:thin;min-width:0;padding-inline:6px;background:var(--bg-input);border:1px solid var(--border-subtle);border-radius:var(--radius-sm)}
.values:focus-within {border-color:var(--accent);box-shadow:0 0 0 3px var(--accent-soft)}
.values button {flex:none;min-width:0;max-width:75%;font-size:13px;padding:3px 6px}
.values button span {overflow:hidden;white-space:nowrap;text-overflow:ellipsis}
.values button svg {flex:none}
.values input {flex:1;min-width:5em;width:0;padding-inline:4px;box-shadow:none;border:none}
</style>
