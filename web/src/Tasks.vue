<script setup lang="ts">
import ConfirmButton from './ConfirmButton.vue'
import LoadingIndicator from './LoadingIndicator.vue'
import {RefreshCw, Square} from '@lucide/vue'
import {computed, ref, shallowRef, watch} from 'vue'
import {taskHistory, taskStatus, stopTask, scan, scanning, scanStateLabels, taskProgress, taskTitle, processingPages, type ScanJob} from './library'
import {user} from './session'

const reasonLabels: Record<string, string> = {
  unindexed: '未索引文件',
  changed: '文件变化',
  analyzer: '解析器更新',
  retry: '重试解析',
  forced: '强制重析',
  metadata: '刷新元数据',
  analysis: '分析卷册',
}

function reasonChips(report: ScanJob['report']): string[] {
  return Object.entries(report.openReasons ?? {}).map(
    ([key, count]) => `${reasonLabels[key] || key} ${count}`
  )
}

function formatDuration(task: ScanJob): string {
  if (!task.finished || task.state === 'interrupted') return ''
  const sec = (task.finished - task.started) / 1000
  return sec < 1 ? `${Math.round(sec * 1000)}ms` : `${sec.toFixed(2)}s`
}

function formatTime(ts: number): string {
  const d = new Date(ts)
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${pad(d.getMonth() + 1)}/${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

const tasks = shallowRef<ScanJob[]>([])
// Keep the pagination cursor in ID order even while a long index is pinned.
const pinned = shallowRef<ScanJob>()
const displayed = computed(() => {
  const index = tasks.value.find(t=>t.progress?.phase==='imageIndex' && t.state==='running') ?? pinned.value
  return index ? [index,...tasks.value.filter(t=>t.id!==index.id)] : tasks.value
})
const scanActive = computed(() => scanning.value || tasks.value.some(task => task.state === 'running' && !processingPages(task.progress)))
const busy = computed(() => scanActive.value || !!pinned.value || tasks.value.some(task => task.state === 'running'))
const error = ref('')
const loaded = ref(false)
const total = ref(0)
const tail = ref<HTMLElement>()
const loadingMore = ref(false)
const moreError = ref(false)
const hasMore = computed(() => tasks.value.length < total.value)
let retryMore: () => void
let stop: (id:number) => Promise<void>
const stopping = ref(new Set<number>())
const stopError = ref('')

watch(user, (owner, _, cleanup) => {
  tasks.value = []
  stopping.value.clear()
  stopError.value = ''
  pinned.value = undefined
  total.value = 0
  loaded.value = moreError.value = loadingMore.value = false
  error.value = ''
  if (!owner?.admin) return
  const request = new AbortController()
  const {signal} = request
  let timer: ReturnType<typeof setTimeout>
  let fetching = false
  let nearEnd = false

  function denied(cause:unknown) {
    if (!(cause instanceof Response) || ![401,403].includes(cause.status)) return false
    request.abort()
    clearTimeout(timer)
    tasks.value = []
    pinned.value = undefined
    total.value = 0
    error.value = '无法访问后台任务，请检查登录状态和管理员权限'
    return true
  }

  stop = async id => {
    if (stopping.value.has(id)) return
    stopping.value.add(id)
    stopError.value = ''
    try {
      await stopTask(id,signal)
      if (!signal.aborted) await refresh()
    } catch (cause) {
      if (signal.aborted || denied(cause)) return
      stopping.value.delete(id)
      stopError.value = '无法停止任务 #' + id + '，请重试'
    }
  }

  async function loadMore() {
    const before = tasks.value.at(-1)?.id
    if (!before || loadingMore.value || !hasMore.value || document.hidden || signal.aborted) return
    loadingMore.value = true
    moreError.value = false
    try {
      const {items} = await taskHistory({before, signal})
      if (signal.aborted || before !== tasks.value.at(-1)?.id) return
      if (items.length) tasks.value = tasks.value.concat(items)
      else total.value = tasks.value.length
    } catch (cause) {
      if (!signal.aborted && !denied(cause)) moreError.value = true
    } finally {
      if (!signal.aborted) loadingMore.value = false
    }
  }
  retryMore = loadMore
  const observer = new IntersectionObserver(entries => {
    for (const entry of entries) {
      if (entry.target !== tail.value) continue
      nearEnd = entry.isIntersecting
      if (nearEnd && !moreError.value) void loadMore()
    }
  }, {rootMargin:'0px 0px 360px'})
  const stopTail = watch(tail, el => {
    observer.disconnect()
    nearEnd = false
    if (el) observer.observe(el)
  }, {flush:'post'})
  function visibilityChanged() {
    clearTimeout(timer)
    if (document.hidden) return
    void refresh()
    if (nearEnd && !moreError.value) void loadMore()
  }
  document.addEventListener('visibilitychange', visibilityChanged)
  const stopScanWatch = watch(scanning, running => {
    if (document.hidden) return
    clearTimeout(timer)
    if (running) timer = setTimeout(refresh, 1000)
    else void refresh()
  })
  cleanup(() => {
    stopScanWatch()
    stopTail()
    observer.disconnect()
    document.removeEventListener('visibilitychange', visibilityChanged)
    request.abort()
    clearTimeout(timer)
  })
  async function refresh() {
    if (fetching || document.hidden || signal.aborted) return
    fetching = true
    clearTimeout(timer)
    try {
      const polling = loaded.value && !error.value
      let latest = polling ? await taskStatus({signal}) : undefined
      if (signal.aborted) return
      const first = tasks.value[0]
      if (polling && !latest && !first) return
      if (!latest || latest.id !== first?.id || latest.state !== first.state) {
        const {items,total:count} = await taskHistory({signal})
        if (signal.aborted) return
        // A long backfill may already be outside the first history page.
        if (!polling && count > items.length) latest = await taskStatus({signal})
        if (signal.aborted) return
        const overlap = tasks.value.findIndex(task => task.id === items.at(-1)?.id)
        tasks.value = overlap < 0 ? items : items.concat(tasks.value.slice(overlap+1))
        total.value = count
      }
      // Only fetch a missing live row or a newly finished row. All other
      // simultaneous jobs can be refreshed from the lightweight status.
      const active = latest?.activeLibraries
      const running = latest?.running ?? {}
      const index = Object.entries(running).find(([,p])=>p?.phase==='imageIndex')
      const indexID = index && Number(index[0])
      if (pinned.value?.id !== indexID) pinned.value = undefined
      if (latest) {
        const changed = tasks.value.filter(t => t.id<=latest.id && t.state==='running' && !(t.id in running)).map(t=>t.id)
        if (indexID && !pinned.value && !tasks.value.some(t=>t.id===indexID)) changed.push(indexID)
        for (const id of changed) {
          const {items} = await taskHistory({before:id+1,signal})
          if (signal.aborted) return
          const row = items[0]
          if (row?.id!==id) continue
          if (tasks.value.some(t=>t.id===id)) tasks.value = tasks.value.map(t=>t.id===id ? row : t)
          else if (row.state==='running') pinned.value = row
        }
        if (pinned.value && index) pinned.value = {...pinned.value,progress:index[1] ?? undefined}
        tasks.value = tasks.value.map(t => {
          if (active && t.libraryId && !t.libraryRemoved && !active[t.libraryId]) t = {...t,libraryRemoved:true}
          return t.state==='running' && t.id in running ? {...t,progress:running[t.id] ?? undefined} : t
        })
      }
      for (const id of stopping.value) {
        if (!displayed.value.some(t=>t.id===id && t.state==='running')) stopping.value.delete(id)
      }
      error.value = ''
    } catch (cause) {
      if (!signal.aborted && !denied(cause)) error.value = '无法读取后台任务'
    } finally {
      fetching = false
      if (!signal.aborted) {
        loaded.value = true
        clearTimeout(timer)
        if (!document.hidden) timer = setTimeout(refresh, busy.value || error.value ? 2000 : 10000)
      }
    }
  }
  void refresh()
}, {immediate:true})

function startScan(task?:ScanJob) {
  void scan(!!task, task?.libraryId, task?.kind, task?.directory)
}
</script>

<template>
  <section class="wrap tasks-page">
    <div v-if="!user?.admin" class="empty-state">需要管理员权限</div>
    <template v-else>
      <div class="tasks-toolbar">
        <span class="tasks-count">
          <template v-if="loaded && (!error || tasks.length)">共 {{ total }} 条任务记录<template v-if="hasMore"> · 已加载 {{ tasks.length }} 条</template></template>
        </span>
        <ConfirmButton class="primary" confirm="确认扫描" :disabled="scanActive" @confirm="startScan()">
          <RefreshCw :size="15" aria-hidden="true"/>
          {{ scanActive ? '扫描中…' : '扫描全部书库' }}
        </ConfirmButton>
      </div>

      <p v-if="stopError" role="alert">{{ stopError }}</p>
      <p v-if="error" role="alert">{{ error }}</p>
      <p v-else-if="loaded && !tasks.length" class="empty-state">暂无任务记录</p>
      <LoadingIndicator v-else-if="!loaded && !tasks.length" label="正在加载任务"/>

      <template v-if="tasks.length">
        <div class="tasks-list">
          <div v-for="task in displayed" :key="task.id" class="task-row" :class="'state-' + task.state">
            <div class="task-main">
              <span class="status-pill" :class="'pill-' + task.state">{{ scanStateLabels[task.state] }}</span>
              <strong class="task-name">{{ taskTitle(task) }}</strong>
              <span class="task-id">#{{ task.id }}</span>
            </div>

            <div class="task-metrics">
              <template v-if="task.progress">
                <span class="metric-chip metric-active">{{ taskProgress(task.progress,!!task.libraryId) }}</span>
                <progress v-if="task.progress.total && ['archives','imageIndex'].includes(task.progress.phase)" class="inline-progress" :aria-label="taskTitle(task)" :value="task.progress.processed" :max="task.progress.total"/>
              </template>

              <template v-else-if="task.state === 'done' || task.state === 'warning' || task.report.indexed">
                <span class="metric-chip">共 <b>{{ task.report.books }}</b> 本</span>
                <span v-if="task.report.directories" class="metric-chip"><b>{{ task.report.directories }}</b> 目录</span>
                <span class="metric-chip" :class="{'metric-highlight': task.report.opened > 0}">
                  解析 <b>{{ task.report.opened }}</b> 归档
                </span>
                <span v-if="task.report.indexed" class="metric-chip">以图搜漫 · 已处理 <b>{{ task.report.indexed }}</b> 卷 · 已索引 <b>{{ task.report.pages ?? 0 }}</b> 页</span>
                <span v-for="reason in reasonChips(task.report)" :key="reason" class="metric-chip metric-reason">{{ reason }}</span>
              </template>

              <button v-if="task.state==='running'" type="button" class="btn-xs"
                :aria-label="'停止任务 #' + task.id" :disabled="stopping.has(task.id)" @click="stop(task.id)">
                <Square :size="12" aria-hidden="true"/>{{ stopping.has(task.id) ? '停止中…' : '停止' }}
              </button>
              <span v-else-if="task.libraryRemoved" class="metric-chip metric-muted">书库已移除</span>
              <button
                v-else-if="['warning', 'failed', 'interrupted', 'canceled'].includes(task.state)"
                type="button"
                class="btn-xs"
                :disabled="scanActive"
                @click="startScan(task)"
              >重试</button>
            </div>

            <div class="task-time">
              <span v-if="formatDuration(task)" class="duration-badge">{{ formatDuration(task) }}</span>
              <time :title="new Date(task.started).toLocaleString()">{{ formatTime(task.started) }}</time>
            </div>

            <ul v-if="task.report.errors?.length" class="task-errors">
              <li v-for="(detail, i) in task.report.errors" :key="i">{{ detail }}</li>
            </ul>
          </div>
        </div>
        <div v-if="hasMore" ref="tail" :key="tasks.at(-1)?.id" class="tasks-tail" role="status">
          <template v-if="moreError">
            <span>无法加载更早的任务</span>
            <button type="button" @click="retryMore()">重新加载</button>
          </template>
          <LoadingIndicator v-else-if="loadingMore" inline label="正在加载更早的任务"/>
        </div>
      </template>
    </template>
  </section>
</template>

<style scoped>
.tasks-toolbar {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 14px;
}

.tasks-tail {
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: 48px;
  gap: 10px;
  font-size: 13px;
  color: var(--text-secondary);
}

.tasks-count {
  font-size: 13.5px;
  color: var(--text-secondary);
}

.tasks-list {
  container-type: inline-size;
  background: var(--bg-surface);
  border: 1px solid var(--border-subtle);
  border-radius: var(--radius-md);
  overflow: hidden;
}

.task-row {
  display: grid;
  grid-template-columns: minmax(190px, auto) 1fr auto;
  align-items: center;
  gap: 8px 16px;
  padding: 10px 16px;
  border-bottom: 1px solid var(--border-subtle);
  font-size: 13.5px;
  transition: background-color 0.15s var(--ease-out);
}
.task-row:last-child {
  border-bottom: 0;
}
.task-row:hover {
  background: rgba(255, 255, 255, 0.025);
}

.task-main {
  display: flex;
  align-items: center;
  gap: 9px;
  min-width: 0;
}

.task-name {
  font-weight: 600;
  color: var(--text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.task-id {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 12px;
  color: var(--text-muted);
}

.status-pill {
  display: inline-flex;
  align-items: center;
  padding: 2px 8px;
  border-radius: 999px;
  font-size: 11.5px;
  font-weight: 600;
  flex-shrink: 0;
}
.pill-canceled {
  background: var(--bg-elevated);
  color: var(--text-secondary);
}
.pill-done {
  background: rgba(34, 197, 94, 0.14);
  color: var(--success);
}
.pill-running {
  background: var(--accent-soft);
  color: var(--accent-hover);
}
.pill-warning {
  background: rgba(245, 158, 11, 0.18);
  color: var(--accent-hover);
}
.pill-failed,
.pill-interrupted {
  background: rgba(239, 68, 68, 0.16);
  color: var(--error);
}

.task-metrics {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.metric-chip {
  max-width: 100%;
  overflow-wrap: anywhere;
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 2px 8px;
  border-radius: 5px;
  background: rgba(255, 255, 255, 0.04);
  border: 1px solid rgba(255, 255, 255, 0.06);
  font-size: 12px;
  color: var(--text-secondary);
}
.metric-chip b {
  color: var(--text-primary);
  font-weight: 600;
}
.metric-highlight {
  background: var(--accent-soft);
  border-color: rgba(245, 166, 35, 0.25);
  color: var(--accent-hover);
}
.metric-highlight b {
  color: var(--accent-hover);
}
.metric-reason {
  color: var(--text-primary);
  background: rgba(255, 255, 255, 0.07);
}
.metric-active {
  color: var(--accent-hover);
}
.metric-muted {
  color: var(--text-muted);
}

.inline-progress {
  width: 96px;
  height: 5px;
  accent-color: var(--accent);
}

.task-time {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 12px;
  color: var(--text-muted);
  white-space: nowrap;
}

.duration-badge {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  padding: 1px 6px;
  border-radius: 4px;
  background: rgba(255, 255, 255, 0.05);
  color: var(--text-secondary);
}

.task-errors {
  grid-column: 1 / -1;
  margin: 4px 0 0;
  padding: 8px 12px 8px 26px;
  border-radius: var(--radius-sm);
  background: rgba(239, 68, 68, 0.1);
  color: var(--error);
  font-size: 12.5px;
  overflow-wrap: anywhere;
}

.btn-xs {
  padding: 3px 9px;
  font-size: 12px;
}

@container (max-width: 820px) {
  .task-row {
    grid-template-columns: minmax(0, 1fr) auto;
  }
  .task-metrics {
    grid-column: 1 / -1;
  }
}
@container (max-width: 540px) {
  .task-row { grid-template-columns: minmax(0, 1fr); gap: 10px; padding: 14px; }
  .task-time { flex-wrap: wrap; }
  .task-name { white-space: normal; overflow-wrap: anywhere; }
}
</style>
