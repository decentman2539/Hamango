<script setup lang="ts">
import LoadingIndicator from './LoadingIndicator.vue'
import {RefreshCw} from '@lucide/vue'
import {computed, onMounted, onUnmounted, ref} from 'vue'
import {recentTasks, scan, scanning, scanStateLabels, type ScanJob} from './library'
import {user} from './session'

const reasonLabels: Record<string, string> = {
  unindexed: '新增索引',
  changed: '文件变化',
  analyzer: '解析器更新',
  retry: '重试解析',
  forced: '强制重析',
  metadata: '刷新元数据',
  analysis: '分析卷册',
}

function taskTitle(task: ScanJob): string {
  const kindMap: Record<string, string> = {
    analysis: '分析书库',
    metadata: '刷新元数据',
    deep: '深度扫描',
  }
  const suffix = (task.kind && kindMap[task.kind]) || '增量扫描'
  return task.libraryName ? `${task.libraryName} · ${suffix}` : `全部书库 · ${suffix}`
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

const tasks = ref<ScanJob[]>([])
const scanActive = computed(() => scanning.value || tasks.value.some(task => task.state === 'running'))
const error = ref('')
const loaded = ref(false)
let timer: ReturnType<typeof setTimeout>
const request = new AbortController()

async function refresh() {
  try {
    tasks.value = await recentTasks(false, request.signal)
    error.value = ''
  } catch {
    if (!request.signal.aborted) error.value = '无法读取后台任务'
  } finally {
    if (!request.signal.aborted) {
      loaded.value = true
      timer = setTimeout(refresh, 2000)
    }
  }
}

onMounted(() => {
  if (user.value?.admin) refresh()
})
onUnmounted(() => {
  request.abort()
  clearTimeout(timer)
})
</script>

<template>
  <section class="wrap tasks-page">
    <div v-if="!user?.admin" class="empty-state">需要管理员权限</div>
    <template v-else>
      <div class="tasks-toolbar">
        <span class="tasks-count">{{ tasks.length }} 条任务记录</span>
        <button type="button" class="primary" :disabled="scanActive" @click="scan()">
          <RefreshCw :size="15" aria-hidden="true"/>
          {{ scanActive ? '扫描中…' : '扫描全部书库' }}
        </button>
      </div>

      <p v-if="error" role="alert">{{ error }}</p>
      <p v-else-if="loaded && !tasks.length" class="empty-state">暂无扫描记录</p>
      <LoadingIndicator v-else-if="!loaded && !tasks.length" label="正在加载任务"/>

      <div v-else-if="tasks.length" class="tasks-list">
        <div v-for="task in tasks" :key="task.id" class="task-row" :class="'state-' + task.state">
          <div class="task-main">
            <span class="status-pill" :class="'pill-' + task.state">{{ scanStateLabels[task.state] }}</span>
            <strong class="task-name">{{ taskTitle(task) }}</strong>
            <span class="task-id">#{{ task.id }}</span>
          </div>

          <div class="task-metrics">
            <template v-if="task.progress">
              <span class="metric-chip metric-active">
                <template v-if="task.progress.libraryName">{{ task.progress.libraryName }} · </template>
                <template v-if="task.progress.phase === 'directories'">检查目录</template>
                <template v-else-if="task.progress.phase === 'archives'">归档 {{ task.progress.processed }}/{{ task.progress.total }}</template>
                <template v-else>更新书目</template>
              </span>
              <progress v-if="task.progress.phase === 'archives'" class="inline-progress" :value="task.progress.processed" :max="task.progress.total"/>
            </template>

            <template v-else-if="task.state === 'done' || task.state === 'warning'">
              <span class="metric-chip">共 <b>{{ task.report.books }}</b> 本</span>
              <span v-if="task.report.directories" class="metric-chip"><b>{{ task.report.directories }}</b> 目录</span>
              <span class="metric-chip" :class="{'metric-highlight': task.report.opened > 0}">
                解析 <b>{{ task.report.opened }}</b> 归档
              </span>
              <span v-for="reason in reasonChips(task.report)" :key="reason" class="metric-chip metric-reason">{{ reason }}</span>
            </template>

            <span v-if="task.libraryRemoved" class="metric-chip metric-muted">书库已移除</span>
            <button
              v-else-if="['warning', 'failed', 'interrupted'].includes(task.state)"
              type="button"
              class="btn-xs"
              :disabled="scanActive"
              @click="scan(true, task.libraryId, task.kind)"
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
.pill-done {
  background: rgba(34, 197, 94, 0.14);
  color: #4ade80;
}
.pill-running {
  background: var(--accent-soft);
  color: var(--accent-hover);
}
.pill-warning {
  background: rgba(245, 158, 11, 0.18);
  color: #fbbf24;
}
.pill-failed,
.pill-interrupted {
  background: rgba(239, 68, 68, 0.16);
  color: #f87171;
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
  color: #fca5a5;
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
