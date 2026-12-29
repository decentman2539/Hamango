<script setup lang="ts">
import {useDismissOutside} from './dismissOutside'
import {KeyRound, Plus, Plug, Check, Copy, RefreshCw} from '@lucide/vue'
import KeyHistory from './KeyHistory.vue'
import ApiDocs from './ApiDocs.vue'
import CopyButton from './CopyButton.vue'
import {user} from './session'
import LoadingIndicator from './LoadingIndicator.vue'
import {nextTick,onMounted,ref} from 'vue'
const syncURL = location.origin + '/koreader'
const serverURL = location.origin
const nameInput = ref<HTMLInputElement>()
const retryButton = ref<HTMLButtonElement>()
const loading = ref(false)
const keyList = ref<HTMLUListElement>()
const recent = ref<HTMLDetailsElement>()
function toggleRecent(event:Event) {
  const details = event.target as HTMLDetailsElement
  if (details.open) recent.value = details
  else if (recent.value === details) recent.value = undefined
}
useDismissOutside(() => !!recent.value, () => [recent.value], () => {
  if (recent.value) recent.value.open = false
})
const secretInput = ref<HTMLInputElement>()
const copyState = ref<'idle' | 'copied' | 'manual'>('idle')
async function copySecret() {
  const target = secret.value
  if (!target) return
  try {
    await navigator.clipboard.writeText(target.key)
    if (secret.value === target) copyState.value = 'copied'
  } catch {
    if (secret.value !== target) return
    secretInput.value?.focus()
    secretInput.value?.select()
    copyState.value = 'manual'
  }
}
const connections = [
  {name:'OPDS 1.2', url:serverURL + '/opds/v1.2/catalog', catalog:true, help:'适合传统阅读器，支持 PSE 的客户端可逐页阅读。用户名填账号邮箱，密码填 API 密钥。'},
  {name:'OPDS 2.0', url:serverURL + '/opds/v2/catalog', catalog:true, help:'适合支持 JSON 目录的阅读器。用户名填账号邮箱，密码填 API 密钥。'},
  {name:'KOReader', url:syncURL, help:'进度同步的自定义服务器填此地址，用户名填 API 密钥，密码填任意非空值。每台设备单独用一枚密钥，切换前先同步。连续滚动时同步的是屏幕顶部的页码。'},
  {name:'Mihon', url:serverURL, help:'在 Komga 扩展中填写服务地址和 API 密钥。仅配置图源时，阅读进度保存在 Mihon 本机。'}
]
interface KeyCall { at:number; route:string; status:number; result:string }
interface Key { id:number; label:string; createdAt?:number; recent?:KeyCall[] }
const outcomes:Record<string,string> = {canceled:'已取消', aborted:'已中断', panic:'异常', failed:'失败', rejected:'拒绝', slow:'慢请求', accepted:'已受理'}
const keys=ref<Key[]>([])
const historyKey=ref<number>()
const label=ref(''), error=ref('')
const secret=ref<{id:number; key:string}>()
const ready=ref(false), busy=ref(false), confirming=ref<number>()
const revokeFailed = ref(false)
function toggleRevoke(id: number) {
  confirming.value = confirming.value === id ? undefined : id
  revokeFailed.value = false
}
const endpoint='/api/me/api-keys'

async function load(){
  if (loading.value || busy.value) return
  loading.value = true
  try{
    const response=await fetch(endpoint)
    if (response.status === 401 || response.status === 403) {
      keys.value = []
      secret.value = undefined
      ready.value = false
    }
    if(!response.ok)throw Error()
    keys.value=await response.json()
    const retryFocused = retryButton.value === document.activeElement
    error.value=''
    ready.value=true
    await nextTick()
    if (retryFocused && document.activeElement === document.body) nameInput.value?.focus()
  }catch{error.value='无法加载密钥'}
  finally{loading.value=false}
}
async function create(){
  if (busy.value || loading.value || secret.value) return
  const submittedLabel = label.value
  const submittedFromName = document.activeElement === nameInput.value
  busy.value=true
  error.value=''
  try{
    const response=await fetch(endpoint,{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({label:submittedLabel})})
    if (!response.ok) {
      const reason = response.status === 400 ? (await response.text()).trim() : ''
      error.value = reason || '无法创建密钥，请稍后重试'
      return
    }
    const key=await response.json()
    keys.value.push({id:key.id,label:key.label,createdAt:key.createdAt})
    copyState.value='idle'
    secret.value={id:key.id,key:key.key}
    const nameUnchanged = label.value === submittedLabel
    if (nameUnchanged) label.value = ''
    await nextTick()
    if (document.activeElement === document.body ||
        (submittedFromName && nameUnchanged && document.activeElement === nameInput.value)) {
      secretInput.value?.focus()
    }
  }catch{error.value='无法创建密钥，请稍后重试'}
  finally{busy.value=false}
}
function dismissSecret() {
  secret.value = undefined
  nameInput.value?.focus()
}
async function revoke(id:number){
  if (busy.value || loading.value) return
  busy.value=true
  error.value=''
  try{
    revokeFailed.value = false
    const response=await fetch(endpoint+'/'+id,{method:'DELETE'})
    if(!response.ok && response.status!==404)throw Error()
    const removedIndex = keys.value.findIndex(key => key.id === id)
    keys.value=keys.value.filter(key=>key.id!==id)
    confirming.value=undefined
    if(secret.value?.id===id) secret.value=undefined
    busy.value = false
    await nextTick()
    if (document.activeElement === document.body) {
      const buttons = keyList.value?.querySelectorAll<HTMLButtonElement>('li .key-actions button')
      const nextButton = buttons?.[Math.min(removedIndex, buttons.length - 1)]
      const target = nextButton ?? nameInput.value
      target?.focus()
    }
  }catch{revokeFailed.value=true}
  finally{busy.value=false}
}
onMounted(load)
</script>
<template>
<section class="wrap key-page">
  <div class="key-layout">
    <section class="panel">
      <div class="key-heading"><KeyRound :size="20"/><h1>API 密钥</h1><small v-if="ready">{{keys.length}} 个有效</small>
        <button v-if="ready" class="history-link" @click="historyKey=0">调用记录</button>
        <button v-if="ready" class="refresh" aria-label="刷新密钥调用记录" title="刷新密钥调用记录" :disabled="loading || busy" @click="load"><RefreshCw :size="15"/></button>
      </div>
      <p class="sub">密钥继承当前{{user?.admin?'管理员':'读者'}}账号的权限。为每台设备单独创建，方便随时撤销。</p>
      <p v-if="error" role="alert">{{error}} <button v-if="!ready" ref="retryButton" :aria-disabled="loading" @click="load">重试</button></p>
      <LoadingIndicator v-if="loading && !ready" label="正在加载密钥"/>
      <template v-if="ready">
        <form class="key-form" @submit.prevent="create">
          <input ref="nameInput" v-model.trim="label" aria-label="密钥名称" required autocomplete="off" placeholder="密钥名称，如平板阅读器">
          <button class="primary" :disabled="busy || loading || !!secret || !label"><Plus :size="16"/>创建密钥</button>
        </form>
        <section v-if="secret" class="new-key">
          <label>新密钥（仅显示一次）<input ref="secretInput" readonly :value="secret.key" @focus="($event.target as HTMLInputElement).select()"></label>
          <div class="key-actions">
            <button @click="copySecret"><Check v-if="copyState==='copied'" :size="15"/><Copy v-else :size="15"/>{{copyState === 'copied' ? '已复制' : '复制密钥'}}</button>
            <button @click="dismissSecret">已保存</button>
          </div>
          <span v-if="copyState === 'manual'" role="status">密钥已选中，请手动复制。</span>
        </section>
        <div v-if="!keys.length" class="no-keys"><KeyRound :size="18"/>暂无密钥</div>
        <ul v-else ref="keyList" class="key-list">
          <li v-for="key in keys" :key="key.id">
            <span>{{key.label}}</span>
            <small>#{{key.id}}<template v-if="key.createdAt"> · 创建于 {{new Date(key.createdAt*1000).toLocaleString('zh-CN')}}</template></small>
            <div class="key-actions">
              <button :disabled="busy || loading" @click="toggleRevoke(key.id)">{{confirming===key.id?'取消':'撤销'}}</button>
              <button v-if="confirming===key.id" class="danger" :aria-disabled="busy || loading" @click="revoke(key.id)">确认撤销</button>
            </div>
            <small v-if="confirming === key.id && revokeFailed" role="alert">撤销失败，请重试</small>
            <details v-if="key.recent?.length" @toggle="toggleRecent">
              <summary>最近调用 · {{new Date(key.recent[0].at).toLocaleString('zh-CN')}} · {{key.recent[0].route}}</summary>
              <button class="history-link" @click="historyKey=key.id">查看 90 天调用记录</button>
              <div v-for="(call, index) in key.recent" :key="index" class="call">
                <time>{{new Date(call.at).toLocaleString('zh-CN')}}</time>
                <code>{{call.route}}</code>
                <span :class="{rejected:call.status >= 400}">{{call.status || ''}} {{outcomes[call.result]}}</span>
              </div>
            </details>
            <small v-else class="unused">近 90 天暂无调用</small>
          </li>
        </ul>
      </template>
    </section>
    <section class="panel connection">
      <div class="key-heading"><Plug :size="20"/><h2>连接阅读器</h2></div>
      <dl>
        <template v-for="item in connections" :key="item.name">
          <dt>{{item.name}}</dt>
          <dd>
            <div class="address">
              <a v-if="item.catalog" :href="item.url">{{item.url}}</a><code v-else>{{item.url}}</code>
              <CopyButton :text="item.url" :label="'复制 '+item.name+' 地址'" compact/>
            </div>
            <small>{{item.help}}</small>
          </dd>
        </template>
      </dl>
    </section>
  </div>
  <KeyHistory v-if="ready && historyKey != null" :selected="historyKey" :keys="keys" :outcomes="outcomes" @dismiss="historyKey=undefined"/>
  <ApiDocs/>
</section>
</template>
<style scoped>
.key-page {max-width:1320px;margin:auto;display:grid;grid-template-columns:minmax(0,1fr);gap:24px}
.key-layout {display:grid;grid-template-columns:minmax(0,1.12fr) minmax(0,1fr);gap:16px}
.panel {padding:18px 20px;border:1px solid var(--border-subtle);background:var(--bg-surface);border-radius:var(--radius-lg);min-width:0}
.key-heading,.key-form,.key-actions,.address,.no-keys {display:flex;align-items:center;gap:8px}
.key-heading {color:var(--accent)}
.key-heading h1,.key-heading h2 {color:var(--text-primary);font-size:18px;margin:0}
.key-heading small {margin-left:auto}
.key-page .history-link {color:var(--accent);font-size:13px;padding:5px 7px}
.key-heading {flex-wrap:wrap}
.refresh {width:32px;height:32px;padding:0;justify-content:center}
.key-list li .unused,.key-list details {grid-column:1/-1;margin-top:6px;font-size:12px}
summary {cursor:pointer;color:var(--accent);padding-block:4px}
.call {display:grid;grid-template-columns:auto minmax(0,1fr) auto;gap:4px 12px;padding-block:6px;border-bottom:1px solid var(--border-subtle)}
.call time {font-variant-numeric:tabular-nums;color:var(--text-secondary)}
.call code {white-space:normal}
.call .rejected {color:var(--error)}
.sub,.key-page small,.no-keys {color:var(--text-secondary);font-size:13px}
.sub {margin:10px 0 14px}
.key-page input {min-width:0;width:100%;font-size:14px}
.key-page button {flex-shrink:0;white-space:nowrap;font-size:14px}
.key-page [role=alert],button.danger {color:var(--error)}
.new-key {display:grid;gap:8px;background:var(--accent-soft);padding:12px;margin-top:12px;border-radius:8px;grid-template-columns:minmax(0,1fr);font-size:13px}
.new-key input {font-family:monospace;margin-top:6px}
.key-list {list-style:none;margin:14px 0 0;padding:0;max-height:290px;overflow:auto}
.key-list li {display:grid;grid-template-columns:minmax(0,1fr) auto;column-gap:8px;align-items:center;padding:10px 0;border-top:1px solid var(--border-subtle);overflow-wrap:anywhere}
.key-list li small {grid-column:1;font-size:12px}
.key-list li .key-actions {grid-column:2;grid-row:1/3}
.key-actions button {padding:6px 10px;font-size:13px}
.no-keys {font-size:14px;margin-top:16px;padding:18px 0;border-top:1px solid var(--border-subtle);justify-content:center}
.connection dl {display:grid;border:0;padding:0;background:none;margin:12px 0 0;grid-template-columns:auto minmax(0,1fr);gap:9px 14px}
.connection dt {font-size:13px;line-height:29px;color:var(--text-primary);font-weight:600}
.connection dd {margin:0;min-width:0}
.address {font:12px/1.5 monospace;justify-content:space-between;overflow-wrap:anywhere}
.address a {color:var(--accent)}
.address :deep(button) {flex-shrink:0}
.connection small {display:block;font-size:12px}
@media(max-width:1040px){.key-layout {grid-template-columns:minmax(0,1fr)}}
@media(max-width:600px){
 .panel {padding:12px}
 .key-form button {padding-inline:10px}
 .call {grid-template-columns:minmax(0,1fr) auto}
 .call code {grid-row:2;grid-column:1/-1}
 .key-form button svg {display:none}
 .connection dl {grid-template-columns:minmax(0,1fr);gap:0}
 .connection dd+dt {margin-top:8px}
 .key-list li:has(.danger) {grid-template-columns:minmax(0,1fr)}
 .key-list li:has(.danger) .key-actions {grid-column:1;grid-row:auto;margin-top:8px}
}
</style>
