<script setup lang="ts">
import {onMounted, onUnmounted, ref} from 'vue'
import AdminDialog from './AdminDialog.vue'
import LoadingIndicator from './LoadingIndicator.vue'
import {accountError, connectionError} from './session'
import {message} from './library'

const emit = defineEmits<{dismiss: []}>()
const fields = [
  ['scan', '目录扫描', '并行读取文件属性，最多 16 路'],
  ['thumbnails', '缩略图生成', '封面、内页缩略图和后台补图'],
  ['transcodes', '阅读转码', '省流图和兼容格式转换'],
  ['previews', '预览图加载', '封面和内页预览的同时加载数'],
] as const
type Limits = Record<typeof fields[number][0], number>
const config = ref<{threads:number; limits:Limits; defaults:Limits}>()
const error = ref('')
const busy = ref(false)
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
  if (!config.value || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const response = await fetch(url, {method:'PUT', headers:{'Content-Type':'application/json'}, body:JSON.stringify(config.value.limits)})
    if (!response.ok) { error.value = await accountError(response); return }
    message.value = '并发设置已保存'
    emit('dismiss')
  } catch { error.value = connectionError }
  finally { busy.value = false }
}
onMounted(load)
onUnmounted(() => request.abort())
</script>

<template>
  <AdminDialog title="并发管理" :busy="busy" @dismiss="emit('dismiss')">
    <form @submit.prevent="save">
      <template v-if="config">
        <p>可用线程 <strong>{{ config.threads }}</strong> · 所有书库共用</p>
        <label v-for="[key, label, hint] in fields" :key="key">
          <span>{{ label }}<output>{{ config.limits[key] }}</output></span>
          <input type="range" :aria-label="label" min="1" :max="config.defaults[key]" step="1"
            v-model.number="config.limits[key]" :disabled="busy">
          <small>{{ hint }}</small>
        </label>
        <small>机械硬盘繁忙时，可先将扫描和缩略图调到 1～2。保存后，新任务和下一批扫描按上限执行。</small>
      </template>
      <LoadingIndicator v-else-if="!error" inline label="读取并发设置"/>
      <p v-if="error" role="alert">{{ error }} <button v-if="!config" type="button" @click="load">重试</button></p>
      <footer v-if="config">
        <button type="button" :disabled="busy" @click="config.limits = {...config.defaults}">恢复默认</button>
        <button class="primary" :disabled="busy">保存</button>
      </footer>
    </form>
  </AdminDialog>
</template>

<style scoped>
form {display:grid; gap:16px; padding:16px 20px; font-size:14px}
p {margin:0}
small {display:block; font-size:12px; line-height:1.55; color:var(--text-secondary)}
label {display:block}
span, footer {display:flex; align-items:center; justify-content:space-between}
output {font-weight:650; font-variant-numeric:tabular-nums; color:var(--accent-hover)}
input[type=range] {display:block; width:100%; margin:3px 0; padding:0; height:22px; accent-color:var(--accent); cursor:pointer}
[role=alert] {color:var(--danger)}
</style>
