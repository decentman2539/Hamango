<script setup lang="ts">
import {onMounted, onUnmounted, ref} from 'vue'
import {Cpu, RotateCcw} from '@lucide/vue'
import LibrarySettingsPanel from './LibrarySettingsPanel.vue'
import LoadingIndicator from './LoadingIndicator.vue'
import {accountError, connectionError} from './session'

const emit = defineEmits<{dismiss: []}>()
const fields = [
  ['scan', '目录扫描'],
  ['background', '后台图片处理'],
  ['transcodes', '阅读转码'],
  ['previews', '预览图加载'],
] as const
type Limits = Record<typeof fields[number][0], number>
const config = ref<{threads:number; limits:Limits; defaults:Limits; maximum:Limits}>()
const error = ref('')
const busy = ref(false)
const saved = ref(false)
defineExpose({busy})
function edited() {
  saved.value = false
  error.value = ''
}
function reset() {
  if (config.value) config.value.limits = {...config.value.defaults}
  edited()
}
const request = new AbortController()
const url = '/api/admin/concurrency'
async function load() {
  error.value = ''
  try {
    const response = await fetch(url, {signal:request.signal})
    if (!response.ok) { error.value = await accountError(response); return }
    config.value = await response.json()
  } catch {
    if (!request.signal.aborted) error.value = connectionError
  }
}
async function save() {
  if (!config.value || busy.value || saved.value) return
  busy.value = true
  error.value = ''
  try {
    const response = await fetch(url, {method:'PUT', headers:{'Content-Type':'application/json'}, body:JSON.stringify(config.value.limits)})
    if (!response.ok) { error.value = await accountError(response); return }
    config.value = await response.json()
    saved.value = true
  } catch { error.value = connectionError }
  finally { busy.value = false }
}
onMounted(load)
onUnmounted(() => request.abort())
</script>

<template>
  <LibrarySettingsPanel label="并发管理" :busy="busy" :saved="saved" @dismiss="emit('dismiss')" @save="save">
    <template #summary>
      <Cpu :size="17" aria-hidden="true"/>
      <strong v-if="config">{{config.threads}} 个可用线程</strong>
      <LoadingIndicator v-else-if="!error" inline label="读取并发设置"/>
      <span v-if="config">全部书库共用</span>
    </template>
    <div v-if="config" class="limits">
      <label v-for="[key, label] in fields" :key="key">
        <span>{{label}}<b>{{config.limits[key]}} <small>/ {{config.maximum[key]}}</small></b></span>
        <input type="range" :aria-label="label" min="1" :max="config.maximum[key]" step="1"
          v-model.number="config.limits[key]" :disabled="busy || config.maximum[key]===1" @input="edited">
      </label>
    </div>
    <p v-if="error" role="alert">{{ error }} <button v-if="!config" type="button" @click="load">重试</button></p>
    <template v-if="config" #hint>扫描归档、计算摘要、预热封面、补齐内页、建立搜图索引和比对作品共用「后台图片处理」的读取上限。阅读优先。</template>
    <template #secondary>
      <button class="reset" type="button" :disabled="busy" @click="reset"><RotateCcw :size="14" aria-hidden="true"/>恢复默认</button>
    </template>
  </LibrarySettingsPanel>
</template>

<style scoped>
.limits {display:grid; grid-template-columns:repeat(4,minmax(0,1fr)); gap:8px 32px; margin:14px 0 10px}
label {min-width:0; font-weight:500}
label span {display:flex; align-items:center; gap:8px; justify-content:space-between}
label b {color:var(--accent-hover); font-weight:650; font-size:16px; font-variant-numeric:tabular-nums; white-space:nowrap}
small {font-size:12px; color:var(--text-secondary); font-weight:400}
input[type=range] {display:block; width:100%; margin:1px 0 0; height:30px; padding:0; cursor:pointer;
  border:none; background:transparent; box-shadow:none; accent-color:var(--brand)}
input:disabled {cursor:default}
.reset {color:var(--text-secondary); background:transparent; border-color:transparent}
[role=alert] {color:var(--danger); margin:6px 0 0}
@container(max-width:760px) {
  .limits {grid-template-columns:repeat(2,minmax(0,1fr)); column-gap:24px}
}
@container(max-width:510px) {
  .limits {column-gap:20px; margin:10px 0 6px}
  label span {font-size:13px; gap:4px}
  label b {font-size:15px}
  .reset {padding-left:4px}
}
@container(max-width:325px) {
  .limits {grid-template-columns:1fr}
}
</style>
