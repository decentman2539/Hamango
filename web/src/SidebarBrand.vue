<script setup lang="ts">
import {computed, onMounted, onUnmounted, ref} from 'vue'
import {ArrowRight, ArrowUpCircle, CircleCheck, ExternalLink, RefreshCw} from '@lucide/vue'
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
  mode: 'manual' | 'source' | 'watchtower'
  state: 'idle' | 'running' | 'restarting' | 'failed'
}

const props = defineProps<{admin:boolean; visible:boolean}>()
defineEmits<{navigate:[]}>()
const showing = ref(false)
const feedback = ref('')
const result = ref<Update>()
const pending = ref('')
const submitting = ref(false)
const error = ref('')
const completed = ref(false)
const updating = computed(() => submitting.value || !!pending.value)
const available = computed(() => result.value?.available && !completed.value)
const title = computed(() => completed.value ? '更新完成' : updating.value ? '正在更新' : '发现新版本')
const label = computed(() => {
  if (feedback.value) return feedback.value
  if (updating.value) return '更新中'
  if (completed.value) return '已更新'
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
  if (!pending.value) deadline = Date.now() + 18 * 60_000
  pending.value = version
}
function installed(version:string) {
  if (!pending.value || version !== pending.value) return false
  appVersion.value = version
  completed.value = true
  pending.value = ''
  return true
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
    if (pending.value) {
      // The new server may already be healthy even if GitHub is unreachable.
      const live = await request('/version')
      if (live.ok) {
        const {version} = await live.json()
        if (lifetime.signal.aborted || installed(version)) return
      }
    }
    const response = await request(endpoint + (refresh ? '?refresh=1' : ''))
    if (!response.ok) throw Error()
    const status: Update = await response.json()
    if (lifetime.signal.aborted || installed(status.current)) return
    appVersion.value = status.current
    result.value = status
    if (refresh) {
      showing.value = status.available
      feedback.value = status.available ? '' : status.current === status.latest ? '已是最新' : '本地较新'
    }
    if (status.state === 'running' || status.state === 'restarting') {
      follow(status.latest)
    } else if (pending.value || status.state === 'failed') {
      error.value = '未能更新到目标版本，请检查服务日志。'
      pending.value = ''
    }
  } catch {
    if (!pending.value) error.value = '暂时无法检查更新，请稍后重试。'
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
      if (updating.value) showing.value = true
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
  error.value = ''
  try {
    const response = await request(endpoint, {
      method:'POST', headers:{'Content-Type':'application/json'},
      body:JSON.stringify({version:status.latest})
    })
    if (response.status === 202) follow(status.latest)
    else if (response.status === 409) error.value = '版本或状态已变化，请关闭窗口后重新检查。'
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
        <button v-if="admin" type="button" class="program-version" :class="{highlight:available && !feedback, failed:feedback==='检查失败'}"
          :title="updating || completed ? '查看更新进度' : '检查 GitHub 更新'" aria-haspopup="dialog" @click="inspect">
          {{appVersion}}
          <strong v-if="label" aria-live="polite">{{label}}</strong>
          <RefreshCw v-else :size="11" aria-hidden="true"/>
        </button>
        <span v-else class="program-version">{{appVersion}}</span>
      </div>
    </Teleport>
    <ThemeSwitch v-if="visible"/>
  </div>
  <Teleport to="body">
    <AdminDialog v-if="showing && result" :title="title" class="update-dialog" @dismiss="close">
      <template #title>
        <span class="heading">
          <CircleCheck v-if="completed" :size="22" aria-hidden="true"/>
          <ArrowUpCircle v-else :size="22" aria-hidden="true"/>{{title}}
          <span class="versions">{{result.current}} <ArrowRight :size="14" aria-label="升级到"/> <b>{{result.latest}}</b></span>
        </span>
      </template>
      <ReleaseNotes :releases="result.releases" :project="project"/>
      <footer aria-live="polite">
        <template v-if="completed">
          <span>已更新至 {{appVersion}}</span>
          <button type="button" class="primary" @click="reload">刷新页面</button>
        </template>
        <span v-else-if="submitting">正在核对版本…</span>
        <span v-else-if="pending">{{result.state === 'restarting' ? '等待服务重启' : '正在更新至 ' + pending}}…</span>
        <template v-else-if="result.mode === 'manual'">
          <span>未启用在线更新 · <a :href="project+'#在线更新'" target="_blank" rel="noopener noreferrer">查看配置</a></span>
          <a class="primary" :href="project+'/releases/tag/v'+result.latest" target="_blank" rel="noopener noreferrer">前往 GitHub <ExternalLink :size="14" aria-hidden="true"/></a>
        </template>
        <template v-else>
          <span v-if="error" role="alert">{{error}}</span>
          <span v-else>请先备份主库。{{result.mode === 'source' ? '拉取源码并构建' : '拉取镜像'}}后将重启服务。</span>
          <ConfirmButton class="primary" confirm="确认更新并重启" @confirm="start">更新至 {{result.latest}}</ConfirmButton>
        </template>
      </footer>
    </AdminDialog>
  </Teleport>
</template>

<style scoped>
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
