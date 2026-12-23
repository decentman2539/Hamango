<script setup lang="ts">
import {onMounted, onUnmounted, ref} from 'vue'
import {Cpu, RotateCcw, ChevronUp, Check} from '@lucide/vue'
import LoadingIndicator from './LoadingIndicator.vue'
import {accountError, connectionError} from './session'

const emit = defineEmits<{dismiss: []}>()
const fields = [
  ['scan', '目录扫描'],
  ['thumbnails', '缩略图生成'],
  ['transcodes', '阅读转码'],
  ['previews', '预览图加载'],
] as const
type Limits = Record<typeof fields[number][0], number>
const config = ref<{threads:number; limits:Limits; defaults:Limits}>()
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
  <section class="panel" aria-label="并发管理" @keydown.esc.prevent.stop="!busy && emit('dismiss')">
    <form @submit.prevent="save">
      <div class="summary">
        <Cpu :size="17" aria-hidden="true"/>
        <strong v-if="config">{{config.threads}} 个可用线程</strong>
        <LoadingIndicator v-else-if="!error" inline label="读取并发设置"/>
        <span v-if="config">全部书库共用</span>
        <button class="icon-btn" type="button" title="收起" aria-label="收起并发管理" :disabled="busy" @click="emit('dismiss')">
          <ChevronUp :size="18" aria-hidden="true"/>
        </button>
      </div>
      <template v-if="config">
        <div class="limits">
          <label v-for="[key, label] in fields" :key="key">
            <span>{{label}}<b>{{config.limits[key]}} <small>/ {{config.defaults[key]}}</small></b></span>
            <input type="range" :aria-label="label" min="1" :max="config.defaults[key]" step="1"
              v-model.number="config.limits[key]" :disabled="busy || config.defaults[key]===1" @input="edited">
          </label>
        </div>
        <footer>
          <span class="hint">磁盘繁忙时，可先把扫描和缩略图调到 1～2。</span>
          <button class="reset" type="button" :disabled="busy" @click="reset"><RotateCcw :size="14" aria-hidden="true"/>恢复默认</button>
          <button class="primary" type="submit" :disabled="busy || saved">
            <Check v-if="saved" :size="15" aria-hidden="true"/>
            <span aria-live="polite">{{busy ? '保存中…' : saved ? '已保存' : '保存'}}</span>
          </button>
        </footer>
      </template>
      <p v-if="error" role="alert">{{ error }} <button v-if="!config" type="button" @click="load">重试</button></p>
    </form>
  </section>
</template>

<style scoped>
.panel {container-type:inline-size; margin-bottom:16px; background:var(--bg-surface);
  border:1px solid var(--border-subtle); border-radius:var(--radius-md); font-size:14px}
form {padding:12px 18px}
.summary,footer,label span {display:flex; align-items:center; gap:8px}
.summary {color:var(--text-secondary); font-size:13px}
.summary strong {color:var(--text-primary); font-weight:600; font-size:14px}
.summary span {border-left:1px solid var(--border-strong); padding-left:10px; line-height:1.15}
.summary button {margin-left:auto}
.limits {display:grid; grid-template-columns:repeat(4,minmax(0,1fr)); gap:8px 32px; margin:14px 0 10px}
label {min-width:0; font-weight:500}
label span {justify-content:space-between}
label b {color:var(--accent-hover); font-weight:650; font-size:16px; font-variant-numeric:tabular-nums}
small,.hint {font-size:12px; color:var(--text-secondary); font-weight:400}
input[type=range] {display:block; width:100%; margin:1px 0 0; height:30px; padding:0; cursor:pointer;
  border:none; background:transparent; box-shadow:none; accent-color:var(--brand)}
input:disabled {cursor:default}
footer {justify-content:flex-end; border-top:1px solid var(--border-subtle); padding:10px 0 0}
.hint {margin-right:auto}
footer button {font-size:13px; min-height:34px; padding:5px 12px}
footer .primary {min-width:80px}
.reset {color:var(--text-secondary); background:transparent; border-color:transparent}
[role=alert] {color:var(--danger); margin:6px 0 0}
@container(max-width:760px) {
  .limits {grid-template-columns:repeat(2,minmax(0,1fr)); column-gap:24px}
}
@container(max-width:510px) {
  form {padding:10px 12px}
  .limits {column-gap:20px; margin:10px 0 6px}
  label span {font-size:13px; gap:4px}
  label b {font-size:15px}
  .hint {display:none}
  footer {padding-top:8px; justify-content:space-between}
  .reset {padding-left:4px}
}
@container(max-width:295px) {
  .limits {grid-template-columns:1fr}
}
</style>
