<script setup lang="ts">
import {computed, onMounted, onUnmounted, ref} from 'vue'
import {ArrowRight, ArrowUpCircle, CircleCheck, ExternalLink, History, RefreshCw, Undo2} from '@lucide/vue'
import AdminDialog from './AdminDialog.vue'
import ConfirmButton from './ConfirmButton.vue'
import ReleaseNotes from './ReleaseNotes.vue'
import ThemeSwitch from './ThemeSwitch.vue'
import {appVersion} from './session'

interface Update {
  current: string
  latest: string
  available: boolean
  releases: {version:string; notes:string}[]
  mode: 'manual' | 'source' | 'compose'
  state: 'idle' | 'running' | 'verifying' | 'rolling_back' | 'rolled_back' | 'failed' | 'succeeded' | 'recovery_failed'
  target?: string
}

const props = defineProps<{admin:boolean; visible:boolean}>()
defineEmits<{navigate:[]}>()
const showing = ref(false)
const historyOpen = ref(false)
declare const __HAMANGO_RELEASES__: Update['releases']
const history = computed(() => {
  const releases = __HAMANGO_RELEASES__
  const current = releases.findIndex(r => r.version === appVersion.value)
  return current > 0 ? releases.slice(current) : releases
})
const feedback = ref('')
const result = ref<Update>()
const pending = ref('')
const submitting = ref(false)
const error = ref('')
const completed = ref(false)
const restored = ref(false)
const restarting = ref(false)
const updating = computed(() => submitting.value || !!pending.value)
const available = computed(() => result.value?.available && !completed.value)
const title = computed(() => completed.value ? '更新完成' : updating.value ? '正在更新' : restored.value ? '已回滚' : '发现新版本')
const label = computed(() => {
  if (feedback.value) return feedback.value
  if (updating.value) return '更新中'
  if (completed.value) return '已更新'
  if (restored.value) return '已回滚'
  return available.value ? '有更新' : ''
})
const endpoint = '/api/admin/update'
const project = 'https://github.com/decentman2539/Hamango'
const lifetime = new AbortController()
let timer: ReturnType<typeof setTimeout>
let clearFeedback: ReturnType<typeof setTimeout>
let checking = false
let checkRequested = false
let nextCheck = 0
let deadline = 0

function inspect() {
  if (updating.value || completed.value) {
    showing.value = true
    return
  }
  if (feedback.value === '检查中') return
  clearTimeout(clearFeedback)
  feedback.value = '检查中'
  if (checking) checkRequested = true
  else void check(true)
}

function schedule() {
  clearTimeout(timer)
  if (document.hidden || lifetime.signal.aborted || completed.value || submitting.value || !props.admin) return
  if (showing.value && !pending.value) return
  timer = setTimeout(() => check(), Math.max(0, nextCheck - Date.now()))
}
function close() {
  showing.value = false
  schedule()
}
function follow(version:string) {
  if (!pending.value) deadline = Date.now() + 35 * 60_000
  pending.value = version
}
function outcome(status:Update) {
  restored.value = status.state === 'rolled_back' && status.target === status.latest && status.current !== status.target
  if (restored.value) error.value = '更新失败，已恢复至 ' + status.current + '。'
  else if (status.state === 'recovery_failed') error.value = '未能恢复旧版本，请检查更新服务日志。'
  else if (status.state === 'failed' && status.target === status.latest) error.value = '更新失败，仍在运行 ' + status.current + '。'
}
async function progress() {
  const response = await request(endpoint+'?progress=1')
  if (!response.ok || !result.value) throw Error()
  const state: Pick<Update,'current'|'target'|'state'> = await response.json()
  if (lifetime.signal.aborted) return
  restarting.value = false
  if (state.target === pending.value && ['running','verifying','rolling_back'].includes(state.state)) return
  if (state.state === 'succeeded' && state.target === pending.value && state.current === pending.value) {
    const live = await request('/version')
    if (!live.ok || (await live.json()).version !== pending.value || lifetime.signal.aborted) return
    appVersion.value = state.current
    completed.value = true
  } else {
    outcome({...result.value,...state})
    if (!error.value) error.value = '未能确认更新结果，请重新检查运行版本。'
  }
  pending.value = ''
}
async function request(path:string, init?:RequestInit) {
  const controller = new AbortController()
  const cancel = () => controller.abort()
  lifetime.signal.addEventListener('abort', cancel)
  const timeout = setTimeout(cancel, 12_000)
  try {
    return await fetch(path, {...init, cache:'no-store', signal:controller.signal})
  } finally {
    clearTimeout(timeout)
    lifetime.signal.removeEventListener('abort', cancel)
  }
}

async function check(refresh = false) {
  if (checking || submitting.value) return
  checking = true
  error.value = ''
  try {
    if (pending.value) return await progress()
    const response = await request(endpoint + (refresh ? '?refresh=1' : ''))
    if (!response.ok) throw Error()
    const status: Update = await response.json()
    if (lifetime.signal.aborted) return
    appVersion.value = status.current
    result.value = status
    if (refresh) {
      showing.value = status.available && !historyOpen.value
      feedback.value = status.available ? '' : status.current === status.latest ? '已是最新' : '本地较新'
    }
    outcome(status)
    if (status.state === 'running' && status.target) follow(status.target)
  } catch {
    if (pending.value) restarting.value = true
    else error.value = '暂时无法检查更新，请稍后重试。'
    if (refresh) feedback.value = '检查失败'
  } finally {
    if (pending.value && Date.now() > deadline) {
      pending.value = ''
      error.value = '等待超时，请重新检查运行版本。'
    }
    checking = false
    if (lifetime.signal.aborted) return
    if (checkRequested) {
      checkRequested = false
      feedback.value = ''
      if (updating.value) showing.value = !historyOpen.value
      else return void check(true)
    }
    if (refresh && feedback.value) clearFeedback = setTimeout(() => { feedback.value = '' }, 4500)
    nextCheck = Date.now() + (pending.value ? 4000 : error.value ? 600_000 : 6 * 3600_000)
    schedule()
  }
}

async function start() {
  const status = result.value
  if (checking || updating.value || !status?.available || status.mode === 'manual') return
  submitting.value = true
  restored.value = restarting.value = false
  error.value = ''
  try {
    const response = await request(endpoint, {
      method:'POST', headers:{'Content-Type':'application/json'},
      body:JSON.stringify({version:status.latest})
    })
    if (response.status === 202) follow(status.latest)
    else if (response.status === 409) error.value = '版本或状态已变化，请关闭窗口后重新检查。'
    else if (response.status === 502) follow(status.latest)
    else error.value = '未能启动更新，请稍后再试。'
  } catch {
    // A replacement can disconnect the old process before its 202 arrives.
    follow(status.latest)
  } finally {
    submitting.value = false
    if (pending.value) nextCheck = Date.now() + 3000
    schedule()
  }
}

function reload() { location.reload() }
onMounted(() => {
  if (!props.admin) return
  nextCheck = Date.now() + 1500
  schedule()
  document.addEventListener('visibilitychange', schedule)
})
onUnmounted(() => {
  clearTimeout(timer)
  clearTimeout(clearFeedback)
  document.removeEventListener('visibilitychange', schedule)
  lifetime.abort()
})
</script>

<template>
  <div class="sidebar-brand">
    <Teleport defer to="#topbar-brand" :disabled="visible">
      <div class="brand-identity">
        <RouterLink to="/" class="brand" @click="$emit('navigate')">
          <img src="/logo.svg" alt="" class="brand-logo">
          <span class="brand-text">Hamango</span>
        </RouterLink>
        <div class="version-row">
          <button v-if="admin" type="button" class="program-version" :class="{highlight:available && !feedback, failed:feedback==='检查失败'}"
            :title="updating || completed ? '查看更新进度' : '检查 GitHub 更新'" aria-haspopup="dialog" @click="inspect">
            {{appVersion}}
            <strong v-if="label" aria-live="polite">{{label}}</strong>
            <RefreshCw v-else :size="11" aria-hidden="true"/>
          </button>
          <span v-else class="program-version">{{appVersion}}</span>
          <button type="button" class="version-history" title="查看历史版本" aria-label="查看历史版本" aria-haspopup="dialog"
            @click="historyOpen=true"><History :size="14" aria-hidden="true"/><span v-if="!label">历史</span></button>
        </div>
      </div>
    </Teleport>
    <ThemeSwitch v-if="visible"/>
  </div>
  <Teleport to="body">
    <AdminDialog v-if="historyOpen" title="历史版本" class="update-dialog" @dismiss="historyOpen=false">
      <template #title><span class="heading"><History :size="20" aria-hidden="true"/>历史版本</span></template>
      <ReleaseNotes :releases="history" :project="project" :current="appVersion"/>
    </AdminDialog>
    <AdminDialog v-if="showing && result" :title="title" class="update-dialog" @dismiss="close">
      <template #title>
        <span class="heading">
          <CircleCheck v-if="completed" :size="22" aria-hidden="true"/>
          <Undo2 v-else-if="restored" :size="22" aria-hidden="true"/>
          <ArrowUpCircle v-else :size="22" aria-hidden="true"/>{{title}}
          <span v-if="!restored" class="versions">{{result.current}} <ArrowRight :size="14" aria-label="升级到"/> <b>{{result.latest}}</b></span>
        </span>
      </template>
      <ReleaseNotes :releases="result.releases" :project="project"/>
      <footer aria-live="polite">
        <template v-if="completed">
          <span>已更新至 {{appVersion}}</span>
          <button type="button" class="primary" @click="reload">刷新页面</button>
        </template>
        <span v-else-if="submitting">正在核对版本…</span>
        <span v-else-if="pending">{{restarting ? '等待服务重启和健康检查' : '正在更新至 ' + pending}}…</span>
        <template v-else-if="result.mode === 'manual'">
          <span>未启用在线更新 · <a :href="project+'#在线更新'" target="_blank" rel="noopener noreferrer">查看配置</a></span>
          <a class="primary" :href="project+'/releases/tag/v'+result.latest" target="_blank" rel="noopener noreferrer">前往 GitHub <ExternalLink :size="14" aria-hidden="true"/></a>
        </template>
        <template v-else>
          <span v-if="error" role="alert">{{error}}</span>
          <span v-else>{{result.mode === 'source' ? '拉取源码并构建' : '拉取镜像'}}后将重启服务。</span>
          <ConfirmButton class="primary" confirm="确认更新并重启" @confirm="start">更新至 {{result.latest}}</ConfirmButton>
        </template>
      </footer>
    </AdminDialog>
  </Teleport>
</template>

<style scoped>
.version-row {display:flex;gap:3px;align-items:center;margin-top:2px}
.version-history {padding:0 4px;gap:3px;height:22px;border:0;background:transparent;color:var(--text-muted);font-size:11px;white-space:nowrap}
.version-history:hover {color:var(--accent);background:var(--accent-soft)}
.update-dialog {
  width:min(600px, calc(100% - 28px));
  border-radius:var(--radius-lg);
  border:1px solid var(--border-subtle);
}
.update-dialog :deep(> div) {display:flex;flex-direction:column;max-height:min(760px, calc(100dvh - 36px))}
.update-dialog :deep(header) {flex:none;padding:12px 16px 12px 24px;height:auto}
.heading, .versions {display:flex;align-items:center;gap:9px}
.heading {flex-wrap:wrap;row-gap:2px}
.heading > svg, .versions b {color:var(--accent)}
.versions {margin-left:6px;font-weight:500;font-size:14px;color:var(--text-muted);font-variant-numeric:tabular-nums}
footer {
  justify-content:space-between;padding:16px 24px;gap:12px;border-top:1px solid var(--border-subtle);
  color:var(--text-secondary);font-size:13px;background:var(--bg-canvas);
}
footer a:not(.primary) {color:var(--accent)}
footer a:hover {text-decoration:underline}
footer .primary {flex:none;font-size:14px;min-width:146px}
[role=alert] {color:var(--error)}
@media (max-width:520px) {
  .update-dialog :deep(header) {padding:12px 12px 12px 16px}
  .versions {flex-basis:100%;margin-left:31px;font-size:13px}
  footer {flex-direction:column;align-items:stretch;gap:8px;padding:12px 16px}
}
</style>
