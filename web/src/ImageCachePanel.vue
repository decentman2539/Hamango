<script setup lang="ts">
import {computed, nextTick, onMounted, onUnmounted, ref} from 'vue'
import {ChevronUp, RefreshCw, Trash2} from '@lucide/vue'
import SizeRing from './SizeRing.vue'
import LoadingIndicator from './LoadingIndicator.vue'
import {formatBytes, libraries, type CacheStatus} from './library'
import {accountError, connectionError} from './session'

const emit = defineEmits<{dismiss: []; changed: []}>()

const kinds = {covers: '封面与书卡', previews: '内页预览', reading: '阅读转码'}
type Kind = keyof typeof kinds
type Group = {count: number; bytes: number; hits: number; misses: number}
type Stats = Record<Kind, Group> & CacheStatus & {
  previewWarm: Omit<CacheStatus['warm'], 'ready'> & {enabled: boolean; lowSpace: boolean}
}
type ConfirmAction = 'clear' | 'previews'
const stats = ref<Stats>()
const focus = ref('')
const colors = {covers:'var(--brand)', previews:'var(--success)', reading:'var(--purple)'}
const slices = computed(() => {
  const data = stats.value
  return data ? (Object.keys(kinds) as Kind[]).map(id => ({id, name:kinds[id], color:colors[id], ...data[id]})) : []
})
const total = computed(() => slices.value.reduce((n,item) => n+item.bytes,0))
const library = ref('')
const scope = computed(() => library.value === '' ? '全部书库' : libraries.value.find(l => l.id === library.value)?.name)
const canWarmPages = computed(() => stats.value?.previewWarm.enabled &&
  (!library.value || libraries.value.some(l => l.id === library.value && l.imageSearch)))
const kind = ref<Kind | 'all'>('previews')
const kindName = computed(() => kind.value === 'all' ? '全部图片' : kinds[kind.value])
const confirming = ref<ConfirmAction>()
const busy = ref(false)
defineExpose({busy})
const cancel = ref<HTMLButtonElement>()
let trigger: HTMLButtonElement | undefined
const refreshing = ref(false)
const blocked = computed(() => busy.value || refreshing.value || !scope.value ||
  !!stats.value?.warm.running || !!stats.value?.previewWarm.running)
const error = ref('')
const notice = ref('')
const endpoint = '/api/admin/image-cache'
const request = new AbortController()
let timer: ReturnType<typeof setTimeout> | undefined

function ask(action: ConfirmAction, event: MouseEvent) {
  trigger = event.currentTarget as HTMLButtonElement
  confirming.value = action
  notice.value = ''
  nextTick(() => cancel.value?.focus())
}
function cancelAction() {
  if (busy.value) return
  if (!confirming.value) return emit('dismiss')
  confirming.value = undefined
  nextTick(() => trigger?.focus())
}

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
      if (response.status === 401 || response.status === 403) {
        stats.value = confirming.value = undefined
      }
      error.value = await accountError(response)
      return
    }
    const current: Stats = await response.json()
    if (request.signal.aborted) return
    stats.value = current
    // The background consumer may not have picked up the queued work yet.
    if (queued || current.warm.running || current.previewWarm.running) timer = setTimeout(() => refresh(), 2000)
  } catch (cause) {
    if (!request.signal.aborted) error.value = cause instanceof TypeError ? connectionError : '无法读取缓存统计'
  } finally {
    refreshing.value = false
  }
}

async function run(action: 'warm' | ConfirmAction) {
  if (blocked.value) return
  clearTimeout(timer)
  busy.value = true
  notice.value = error.value = ''
  try {
    const response = await fetch(endpoint + (action === 'clear' ? '/clear' : '/warm'), {
      method: 'POST',
      headers: {'Content-Type': 'application/json'},
      signal: request.signal,
      body: JSON.stringify({library: library.value || undefined, kind: action === 'clear' ? kind.value : action === 'previews' ? 'previews' : undefined}),
    })
    if (!response.ok) {
      if (response.status === 409) {
        confirming.value = undefined
        await refresh()
      }
      error.value = response.status === 404 ? '书库已移除' : await accountError(response)
      return
    }
    emit('changed')
    confirming.value = undefined
    notice.value = scope.value + ' · ' + (action === 'clear' ? '已清理' + kindName.value + '缓存'
      : action === 'previews' ? '已提交补齐内页任务' : '已提交封面预热')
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
  <section class="cache-panel" aria-label="图片缓存" @keydown.esc.prevent.stop="cancelAction">
    <div class="cache">
      <div class="summary">
        <strong>全库统计</strong>
        <span v-if="stats">磁盘占用 {{ formatBytes(stats.fileBytes) }}</span>
        <button type="button" aria-label="刷新缓存统计" title="刷新缓存统计" :disabled="busy || refreshing" @click="refresh()">
          <LoadingIndicator v-if="refreshing" inline label="更新缓存统计"/>
          <RefreshCw v-else :size="15" aria-hidden="true"/>
        </button>
        <button type="button" class="icon-btn" title="收起" aria-label="收起图片缓存" :disabled="busy" @click="emit('dismiss')">
          <ChevronUp :size="18" aria-hidden="true"/>
        </button>
      </div>
      <template v-if="stats">
        <div class="breakdown">
          <SizeRing v-model:focus="focus" :items="slices" :total="total" label="图片合计"/>
          <div class="legend">
            <button v-for="slice in slices" :key="slice.id" type="button" :style="{'--swatch':slice.color}"
              :class="{highlight:focus===slice.id}" :title="'命中 '+slice.hits+' 次，未命中 '+slice.misses+' 次'"
              @mouseenter="focus=slice.id" @mouseleave="focus=''" @focus="focus=slice.id" @blur="focus=''"
              @click="focus=slice.id">
              <i/><strong>{{ slice.name }}</strong><b>{{ formatBytes(slice.bytes) }}</b>
              <small>{{ slice.count.toLocaleString() }} 张 · 命中率 {{ hitRate(slice) }}</small>
            </button>
          </div>
        </div>
        <div v-if="stats.warm.running || stats.warm.total" class="task">
          <div>
            <span>{{ stats.warm.running ? '封面预热中' : '上次预热封面' }} {{ stats.warm.checked }} / {{ stats.warm.total }}</span>
            <span>复用 {{ stats.warm.ready }}</span>
            <span v-if="stats.warm.failed" class="failure">失败 {{ stats.warm.failed }}</span>
          </div>
          <progress v-if="stats.warm.running" aria-label="封面预热进度" :value="stats.warm.checked" :max="stats.warm.total || 1"/>
        </div>
        <div v-if="stats.previewWarm.running || stats.previewWarm.total" class="task">
          <div>
            <span>{{ stats.previewWarm.running ? '正在补齐内页' : '上次补齐内页' }} {{ stats.previewWarm.checked }} / {{ stats.previewWarm.total }} 卷</span>
            <span v-if="stats.previewWarm.failed" class="failure">失败 {{ stats.previewWarm.failed }} 卷</span>
          </div>
          <span v-if="stats.previewWarm.lowSpace" class="failure">磁盘空间不足，已停止补齐。释放空间后可继续。</span>
          <progress v-if="stats.previewWarm.running" aria-label="补齐内页进度" :value="stats.previewWarm.checked" :max="stats.previewWarm.total || 1"/>
        </div>
        <div class="controls" :class="{expanded:canWarmPages}">
          <label>操作范围
            <select v-model="library" :disabled="busy || !!confirming" @change="notice = ''">
              <option value="">全部书库</option>
              <option v-for="l in libraries" :key="l.id" :value="l.id">{{ l.name }}</option>
            </select>
          </label>
          <div class="warm">
            <button type="button" class="primary" :disabled="blocked || !!confirming" @click="run('warm')">预热封面</button>
            <button v-if="canWarmPages" type="button" :disabled="blocked || !!confirming" @click="ask('previews',$event)">补齐内页</button>
          </div>
          <label>清理类型
            <select v-model="kind" :disabled="busy || !!confirming" @change="notice = ''">
              <option v-for="(label, key) in kinds" :key="key" :value="key">{{ label }}</option>
              <option value="all">全部图片</option>
            </select>
          </label>
          <button type="button" :disabled="blocked || !!confirming" @click="ask('clear',$event)">
            <Trash2 :size="14" aria-hidden="true"/>清理
          </button>
        </div>
        <div v-if="confirming && scope" class="confirm">
          <p v-if="confirming === 'previews'">补齐「{{ library ? scope : '已开启以图搜漫的书库' }}」缺失的正文缩略图？将读取原文件并额外占用磁盘空间。</p>
          <p v-else>清理「{{ scope }}」的{{ kindName }}缓存？原文件和手动封面会保留。<template v-if="kind === 'previews' || kind === 'all'">搜索索引不会删除。</template></p>
          <button ref="cancel" type="button" :disabled="busy" @click="cancelAction">取消</button>
          <button type="button" :class="confirming === 'clear' ? 'failure' : 'primary'" :disabled="blocked" @click="run(confirming)">
            {{ confirming === 'clear' ? '确认清理' : '确认补齐' }}
          </button>
        </div>
      </template>
      <p v-if="!scope || error" role="alert" class="failure">{{ !scope ? '书库已移除' : error }}</p>
      <p v-else-if="notice" role="status">{{ notice }}</p>
    </div>
  </section>
</template>

<style scoped>
.cache-panel {container-type:inline-size; flex:1; min-width:0}
.cache {display:grid; grid-template-columns:minmax(0,1fr); gap:10px; font-size:13px; overflow-wrap:anywhere}
.summary, .task div {display:flex; align-items:center; flex-wrap:wrap; gap:4px 8px}
.summary strong {font-size:14px; margin-right:auto}
.summary button {width:32px; height:32px; padding:0}
.summary span, .task, label {color:var(--text-secondary)}
.breakdown {display:flex; align-items:center; gap:8px; background:var(--bg-input); padding:8px; border-radius:var(--radius-md)}
.ring {width:min(36%,142px); --ring-font:clamp(12px,4.4cqi,17px)}
.legend {flex:1; min-width:0; display:grid; gap:3px}
.legend button {display:grid; grid-template-columns:8px 1fr auto; text-align:left; gap:3px 6px;
  padding:5px 6px; background:transparent; border:none; border-radius:8px}
.legend .highlight, .legend button:hover {background:var(--bg-elevated); box-shadow:var(--shadow-md)}
.legend i {background:var(--swatch); border-radius:50%; height:8px}
.legend b {font-weight:500; white-space:nowrap}
.legend small {grid-column:2/-1; font-size:12px; color:var(--text-secondary)}
.task {font-size:12px}
.task div {justify-content:space-between}
progress {width:100%; height:5px; accent-color:var(--accent)}
.controls {display:grid; grid-template-columns:minmax(0,1fr) auto; gap:8px; padding-top:10px; border-top:1px solid var(--border-subtle)}
.controls button {padding:8px 10px}
.warm {display:flex; gap:8px}
.warm button {flex:1; white-space:nowrap}
label {display:grid; grid-template-columns:auto minmax(0,1fr); align-items:center; gap:8px}
select {width:100%; min-width:0; padding:8px}
.confirm {text-align:right}
.confirm p {text-align:left; margin-bottom:8px}
.confirm button + button {margin-left:8px}
p {margin:0; line-height:1.5}
.failure {color:var(--error)}
@container (max-width:480px) {
  .cache-panel {width:100%; flex:none; margin-top:6px; border-top:1px solid var(--border-subtle); padding-top:12px}
}
@container (max-width:380px) {
  .expanded label:first-child, .expanded .warm {grid-column:1/-1}
}
@container (max-width:320px) {
  .breakdown {flex-direction:column; gap:2px}
  .legend {width:100%}
  .ring {width:112px; --ring-font:15px}
  .summary span {font-size:12px}
  .controls {gap:6px}
}
</style>
