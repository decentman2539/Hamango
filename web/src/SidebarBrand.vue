<script setup lang="ts">
import {computed, onMounted, onUnmounted, ref, watch} from 'vue'
import {ChevronDown, ExternalLink, RefreshCw} from '@lucide/vue'
import ConfirmButton from './ConfirmButton.vue'
import ThemeSwitch from './ThemeSwitch.vue'
import {appVersion} from './session'

interface Update {
  current: string
  latest: string
  available: boolean
  notes?: string
  mode: 'manual' | 'source' | 'watchtower'
  state: 'idle' | 'running' | 'restarting' | 'failed'
}

const props = defineProps<{admin:boolean; visible:boolean}>()
defineEmits<{navigate:[]}>()
const trigger = ref<HTMLButtonElement>()
const expanded = ref(false)
const result = ref<Update>()
const available = computed(() => result.value?.available)
const pending = ref('')
const busy = ref(false)
const error = ref('')
const completed = ref(false)
const endpoint = '/api/admin/update'
const project = 'https://github.com/decentman2539/Hamango'
const lifetime = new AbortController()
let timer: ReturnType<typeof setTimeout>
let nextCheck = 0
let deadline = 0

function close() {
  expanded.value = false
  trigger.value?.focus({preventScroll:true})
}
function open() {
  if (!expanded.value) toggle()
  trigger.value?.focus({preventScroll:true})
}
defineExpose({available, open})
function toggle() {
  if (expanded.value) return close()
  expanded.value = true
  if (!result.value && !error.value) void check()
}
watch(() => props.visible, shown => { if (!shown) expanded.value = false })

function schedule() {
  clearTimeout(timer)
  if (document.hidden || lifetime.signal.aborted || completed.value || !props.admin) return
  timer = setTimeout(() => check(), Math.max(0, nextCheck - Date.now()))
}
function follow(version:string) {
  if (!pending.value) deadline = Date.now() + 18 * 60_000
  pending.value = version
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
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    if (pending.value) {
      // The new server may already be healthy even if GitHub is unreachable.
      const live = await request('/version')
      if (live.ok && (await live.json()).version === pending.value) {
        if (lifetime.signal.aborted) return
        appVersion.value = pending.value
        completed.value = true
        result.value = undefined
        pending.value = ''
        return
      }
    }
    const response = await request(endpoint + (refresh ? '?refresh=1' : ''))
    if (!response.ok) throw Error()
    const status: Update = await response.json()
    if (lifetime.signal.aborted) return
    appVersion.value = status.current
    result.value = status
    if (status.state === 'running' || status.state === 'restarting') {
      follow(status.latest)
    } else if (pending.value || status.state === 'failed') {
      completed.value = pending.value === status.current
      if (!completed.value) error.value = '未能更新到目标版本，请检查服务日志。'
      pending.value = ''
    }
  } catch {
    if (!pending.value) error.value = '暂时无法检查更新，请稍后重试。'
  } finally {
    if (pending.value && Date.now() > deadline) {
      pending.value = ''
      error.value = '等待超时，请重新检查运行版本。'
    }
    busy.value = false
    nextCheck = Date.now() + (pending.value ? 4000 : error.value ? 600_000 : 6 * 3600_000)
    schedule()
  }
}

async function start() {
  const status = result.value
  if (busy.value || pending.value || !status?.available || status.mode === 'manual') return
  busy.value = true
  error.value = ''
  try {
    const response = await request(endpoint, {
      method:'POST', headers:{'Content-Type':'application/json'},
      body:JSON.stringify({version:status.latest})
    })
    if (response.status === 202) follow(status.latest)
    else if (response.status === 409) {
      result.value = undefined
      error.value = '版本或更新状态已变化，请重新检查。'
    } else error.value = '未能启动更新，请重新检查。'
  } catch {
    // A replacement can disconnect the old process before its 202 arrives.
    follow(status.latest)
  } finally {
    busy.value = false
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
  document.removeEventListener('visibilitychange', schedule)
  lifetime.abort()
})
</script>

<template>
  <div class="sidebar-brand">
    <div class="brand-identity">
      <RouterLink to="/" class="brand" @click="$emit('navigate')">
        <img src="/logo.svg" alt="" class="brand-logo">
        <span class="brand-text">Hamango</span>
      </RouterLink>
      <button v-if="admin" ref="trigger" type="button" class="program-version" :class="{highlight:available || completed}"
        :aria-expanded="expanded" aria-controls="program-update" title="版本与更新"
        @click="toggle" @keydown.esc="expanded && ($event.stopPropagation(), close())">
        {{appVersion}}<strong v-if="pending">更新中</strong><strong v-else-if="completed">已更新</strong><strong v-else-if="available">有更新</strong>
        <ChevronDown :size="13" aria-hidden="true"/>
      </button>
      <span v-else class="program-version">{{appVersion}}</span>
    </div>
    <ThemeSwitch v-if="visible"/>
  </div>
  <section v-if="expanded" id="program-update" aria-label="程序更新" @keydown.esc.stop="close">
    <div role="status">
      <template v-if="completed">已更新至 {{appVersion}}</template>
      <template v-else-if="pending">{{result?.state === 'restarting' ? '等待服务重启' : '正在更新至 ' + pending}}…</template>
      <template v-else-if="busy">正在检查更新…</template>
      <template v-else-if="result && !error">
        <b v-if="available">发现新版 {{result.latest}}</b>
        <template v-else>{{result.current === result.latest ? '已是最新版本' : '当前版本领先于正式版'}}</template>
      </template>
    </div>
    <p v-if="error" role="alert">{{error}}</p>
    <button v-if="completed" type="button" @click="reload">刷新页面</button>
    <template v-else-if="!pending">
      <p v-if="available && result?.notes" class="notes" tabindex="0">{{result.notes}}</p>
      <div class="actions">
        <button type="button" :disabled="busy" @click="check(true)"><RefreshCw :size="13" aria-hidden="true"/>检查更新</button>
        <a :href="project+'/releases/'+(result ? 'tag/v'+result.latest : 'latest')" target="_blank" rel="noopener noreferrer">发行说明<ExternalLink :size="12" aria-hidden="true"/></a>
      </div>
      <template v-if="available && result">
        <p v-if="result.mode === 'manual'">未启用在线更新。<a :href="project+'#在线更新'" target="_blank" rel="noopener noreferrer">查看配置</a></p>
        <template v-else>
          <p>请先备份主库。{{result.mode === 'source' ? '拉取源码并构建' : '拉取镜像'}}后将重启服务。</p>
          <ConfirmButton class="primary" confirm="确认更新并重启" :disabled="busy" @confirm="start">更新至 {{result.latest}}</ConfirmButton>
        </template>
      </template>
    </template>
  </section>
</template>

<style scoped>
section {
  flex:none;max-height:50dvh;overflow-y:auto;overscroll-behavior:contain;
  display:grid;gap:9px;padding:12px 14px;border-bottom:1px solid var(--border-subtle);
  color:var(--text-secondary);background:var(--bg-canvas);font-size:13px;
}
[role=status] {color:var(--text-primary)}
[role=status]:empty {display:none}
[role=alert] {color:var(--error)}
p {margin:0;overflow-wrap:anywhere}
.notes {white-space:pre-line;max-height:16dvh;overflow-y:auto;scrollbar-width:thin}
.actions {display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:4px}
section button {padding:5px 9px;font-size:13px}
section a {display:inline-flex;align-items:center;gap:3px;color:var(--accent)}
section a:hover {text-decoration:underline}
</style>
