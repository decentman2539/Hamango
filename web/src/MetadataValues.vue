<script setup lang="ts">
import {X} from '@lucide/vue'

const props=defineProps<{label:string; tags?:boolean}>()
const values = defineModel<string[] | null>({required:true})
const pending = defineModel<string>('pending', {default:''})
function append() {
  const input = props.tags ? pending.value.split(/[,，\n]/) : [pending.value]
  const added = input.map(value => value.trim()).filter(Boolean)
  if (added.length) values.value = [...new Set([...(values.value ?? []), ...added])]
  pending.value = ''
}
defineExpose({append})
function confirm(event:KeyboardEvent) {
  if (event.isComposing) return
  event.preventDefault()
  append()
}
</script>

<template>
  <div class="value-field">
    <span>{{label}}</span>
    <div class="values" :class="{tags}">
      <button v-for="(value,i) in values" :key="value" type="button" :title="'移除 '+value" :aria-label="'移除 '+value"
        @click="values=values?.filter((_,index)=>index!==i) ?? []">
        <span>{{value}}</span><X :size="14" aria-hidden="true"/>
      </button>
      <input v-model="pending" :aria-label="label" @keydown.enter="confirm" @blur="!tags && append()">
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
.values.tags {flex-wrap:wrap;overflow:visible;padding:6px}
.tags button {max-width:100%;height:auto}
.tags button span {white-space:normal;overflow-wrap:anywhere}
.tags input {min-width:9em;padding-block:5px}
</style>
