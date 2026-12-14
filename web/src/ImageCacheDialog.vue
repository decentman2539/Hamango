<script setup lang="ts">
import {computed, onMounted, onUnmounted, ref} from 'vue'
import {RefreshCw, Trash2} from '@lucide/vue'
import AdminDialog from './AdminDialog.vue'
import LoadingIndicator from './LoadingIndicator.vue'
import {formatBytes, libraries} from './library'
import {accountError, connectionError} from './session'

const props = defineProps<{initialLibrary: string}>()
defineEmits<{dismiss: []}>()

const kinds = {covers: '封面与书卡', previews: '内页预览', reading: '阅读转码'}
type Kind = keyof typeof kinds
type Group = {count: number; bytes: number; hits: number; misses: number}
type Stats = Record<Kind, Group> & {
  fileBytes: number
  warm: {running: boolean; total: number; checked: number; ready: number; failed: number}
}
const stats = ref<Stats>()
const library = ref(props.initialLibrary)
const scope = computed(() => library.value === '' ? '全部书库' : libraries.value.find(l => l.id === library.value)?.name)
const kind = ref<Kind | 'all'>('previews')
const kindName = computed(() => kind.value === 'all' ? '全部图片' : kinds[kind.value])
const confirming = ref(false)
const busy = ref(false)
const refreshing = ref(false)
const error = ref('')
const notice = ref('')
const endpoint = '/api/admin/image-cache'
const request = new AbortController()
let timer: ReturnType<typeof setTimeout> | undefined

function hitRate({hits, misses}: Group) {
  if (!hits) return misses ? '0%' : '—'
  if (!misses) return '100%'
  const rate = 100 * hits / (hits + misses)
  return rate < 0.1 ? '<0.1%' : rate > 99.9 ? '>99.9%' : rate.toFixed(1) + '%'
}

async function refresh(queued = false) {
  if (refreshing.value || request.signal.aborted) return
  clearTimeout(timer)
  refreshing.value = true
  error.value = ''
  try {
    const response = await fetch(endpoint, {signal: request.signal})
    if (!response.ok) {
      error.value = await accountError(response)
      return
    }
    const current: Stats = await response.json()
    if (request.signal.aborted) return
    stats.value = current
    // The background consumer may not have picked up the queued work yet.
    if (queued || current.warm.running) timer = setTimeout(() => refresh(), 2000)
  } catch (cause) {
    if (!request.signal.aborted) error.value = cause instanceof TypeError ? connectionError : '无法读取缓存统计'
  } finally {
    refreshing.value = false
  }
}

async function run(action: 'warm' | 'clear') {
  if (busy.value || refreshing.value || !scope.value) return
  clearTimeout(timer)
  busy.value = true
  notice.value = error.value = ''
  try {
    const response = await fetch(endpoint + '/' + action, {
      method: 'POST',
      headers: {'Content-Type': 'application/json'},
      signal: request.signal,
      body: JSON.stringify({library: library.value || undefined, kind: action === 'clear' ? kind.value : undefined}),
    })
    if (!response.ok) {
      error.value = response.status === 404 ? '书库已移除' : await accountError(response)
      return
    }
    confirming.value = false
    notice.value = scope.value + (action === 'clear' ? ' · 已清理' + kindName.value + '缓存' : ' · 已提交封面预热')
    await refresh(action === 'warm')
  } catch {
    if (!request.signal.aborted) error.value = connectionError
  } finally {
    busy.value = false
  }
}

onMounted(refresh)
onUnmounted(() => {
  clearTimeout(timer)
  request.abort()
})
</script>

<template>
  <AdminDialog title="图片缓存" :busy="busy" @dismiss="$emit('dismiss')">
    <section class="cache">
      <div class="summary">
        <strong>全库统计</strong>
        <span v-if="stats">磁盘占用 {{ formatBytes(stats.fileBytes) }}</span>
        <button type="button" aria-label="刷新缓存统计" title="刷新缓存统计" :disabled="busy || refreshing" @click="refresh()">
          <LoadingIndicator v-if="refreshing" inline label="更新缓存统计"/>
          <RefreshCw v-else :size="15" aria-hidden="true"/>
        </button>
      </div>
      <template v-if="stats">
        <table aria-label="全库图片缓存统计">
          <thead><tr><th>类型</th><th>数量</th><th>图片大小</th><th>命中率</th></tr></thead>
          <tbody>
            <tr v-for="(label, key) in kinds" :key="key">
              <th scope="row">{{ label }}</th>
              <td>{{ stats[key].count.toLocaleString() }}</td>
              <td>{{ formatBytes(stats[key].bytes) }}</td>
              <td :title="'命中 ' + stats[key].hits + ' 次，未命中 ' + stats[key].misses + ' 次'">{{ hitRate(stats[key]) }}</td>
            </tr>
          </tbody>
        </table>
        <div v-if="stats.warm.running || stats.warm.total" class="task">
          <div>
            <span>{{ stats.warm.running ? '封面预热中' : '上次预热' }} {{ stats.warm.checked }} / {{ stats.warm.total }}</span>
            <span>复用 {{ stats.warm.ready }}</span>
            <span v-if="stats.warm.failed" class="failure">失败 {{ stats.warm.failed }}</span>
          </div>
          <progress v-if="stats.warm.running" aria-label="封面预热进度" :value="stats.warm.checked" :max="stats.warm.total || 1"/>
        </div>
        <div class="controls">
          <label>操作范围
            <select v-model="library" :disabled="busy || confirming" @change="notice = ''">
              <option value="">全部书库</option>
              <option v-for="l in libraries" :key="l.id" :value="l.id">{{ l.name }}</option>
            </select>
          </label>
          <button type="button" class="primary" :disabled="busy || refreshing || confirming || !scope || stats.warm.running" @click="run('warm')">预热封面</button>
          <label>清理类型
            <select v-model="kind" :disabled="busy || confirming" @change="notice = ''">
              <option v-for="(label, key) in kinds" :key="key" :value="key">{{ label }}</option>
              <option value="all">全部图片</option>
            </select>
          </label>
          <button type="button" :disabled="busy || refreshing || confirming || !scope || stats.warm.running" @click="confirming = true; notice = ''">
            <Trash2 :size="14" aria-hidden="true"/>清理
          </button>
        </div>
        <div v-if="confirming && scope" class="confirm">
          <p>清理「{{ scope }}」的{{ kindName }}缓存？原文件和手动封面会保留。</p>
          <button type="button" :disabled="busy" @click="confirming = false">取消</button>
          <button type="button" class="failure" :disabled="busy || refreshing || stats.warm.running" @click="run('clear')">确认清理</button>
        </div>
      </template>
      <p v-if="!scope || error" role="alert" class="failure">{{ !scope ? '书库已移除' : error }}</p>
      <p v-else-if="notice" role="status">{{ notice }}</p>
    </section>
  </AdminDialog>
</template>

<style scoped>
.cache {display:grid; gap:12px; padding:12px 18px 18px; font-size:13px; font-variant-numeric:tabular-nums}
.summary, .task div {display:flex; align-items:center; flex-wrap:wrap; gap:6px 12px}
.summary strong {font-size:14px; margin-right:auto}
.summary button {width:32px; height:32px; padding:0}
.summary span, .task, label, thead {color:var(--text-secondary)}
table {border-collapse:collapse; width:100%}
th, td {font-weight:400; text-align:right; padding:6px 0}
th:first-child {text-align:left}
thead, .task {font-size:12px}
tbody tr {border-top:1px solid var(--border-subtle)}
.task div {justify-content:space-between}
progress {width:100%; height:5px; accent-color:var(--accent)}
.controls {display:grid; grid-template-columns:minmax(0,1fr) auto; gap:8px; padding-top:14px; border-top:1px solid var(--border-strong)}
label {display:grid; grid-template-columns:auto minmax(0,1fr); align-items:center; gap:10px}
select {width:100%; max-width:none; padding:8px}
.confirm {text-align:right}
.confirm p {text-align:left; margin-bottom:8px}
.confirm button + button {margin-left:8px}
p {margin:0; line-height:1.5}
.failure {color:#fca5a5}
@media (max-width:400px) {
  .cache {padding:10px 12px 14px; font-size:12px}
  .controls button {padding:8px 10px}
}
</style>
