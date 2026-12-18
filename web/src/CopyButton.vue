<script setup lang="ts">
import {Check, Copy} from '@lucide/vue'
import {ref, watch} from 'vue'

const props = defineProps<{text:string; label:string; compact?:boolean}>()
const state = ref<'ready'|'done'|'manual'>('ready')
const button=ref<HTMLButtonElement>()
watch(()=>props.text,()=>state.value='ready')
async function copy() {
  const value = props.text
  try {
    await navigator.clipboard.writeText(value)
  } catch {
    if (!button.value || value!==props.text) return
    // Plain HTTP on a NAS may have no Clipboard API.
    const field = document.createElement('textarea')
    field.value=value
    field.style.cssText='position:fixed;left:0;top:0;opacity:0'
    document.body.append(field)
    field.select()
    let copied=false
    try { copied=document.execCommand('copy') } catch { /* Leave the source selected below. */ }
    field.remove()
    button.value.focus({preventScroll:true})
    if(!copied) {
      const source=button.value.parentElement?.querySelector('pre,code,a')
      if(source) window.getSelection()?.selectAllChildren(source)
      state.value='manual'
      return
    }
  }
  if (value===props.text) state.value='done'
}
</script>
<template>
  <button ref="button" type="button" class="copy" :title="label" :aria-label="state==='done'?'已复制':label" @click="copy">
    <Check v-if="state==='done'" :size="15"/><Copy v-else :size="15"/>
    <span v-if="!compact || state==='manual'">{{state==='done'?'已复制':state==='manual'?'请手动复制':label}}</span>
  </button>
</template>
<style scoped>
.copy {padding:6px 8px;font-size:12px;color:var(--text-secondary);border-color:transparent;background:none}
.copy:hover {color:var(--text-primary)}
</style>
