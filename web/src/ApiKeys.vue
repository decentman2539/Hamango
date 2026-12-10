<script setup lang="ts">
import {nextTick,onMounted,ref} from 'vue'
const catalogURL = location.origin + '/opds/v2/catalog'
const syncURL = location.origin + '/koreader'
const serverURL = location.origin
const nameInput = ref<HTMLInputElement>()
const retryButton = ref<HTMLButtonElement>()
const loading = ref(false)
const keyList = ref<HTMLUListElement>()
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
interface Key { id:number; label:string }
const keys=ref<Key[]>([])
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
  if (loading.value) return
  loading.value = true
  try{
    const response=await fetch(endpoint)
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
  if (busy.value || secret.value) return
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
    keys.value.push({id:key.id,label:key.label})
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
  if (busy.value) return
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
      const buttons = keyList.value?.querySelectorAll<HTMLButtonElement>('li button')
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
  <h1>API 密钥</h1>
  <p v-if="error" role="alert">{{error}} <button v-if="!ready" ref="retryButton" :aria-disabled="loading" @click="load">重试</button></p>
  <template v-if="ready">
    <form class="key-form" @submit.prevent="create">
      <label>密钥名称 <input ref="nameInput" v-model.trim="label" required placeholder="例如：平板阅读器"></label>
      <button class="primary" :disabled="busy || !!secret || !label">创建密钥</button>
    </form>
    <section v-if="secret" class="new-key">
      <label>新密钥（仅显示一次）<input ref="secretInput" readonly :value="secret.key" @focus="($event.target as HTMLInputElement).select()"></label>
      <div class="actions">
        <button @click="copySecret">{{copyState === 'copied' ? '已复制' : '复制密钥'}}</button>
        <button @click="dismissSecret">已保存</button>
        <span v-if="copyState === 'manual'" role="status">密钥已选中，请手动复制。</span>
      </div>
    </section>
    <p v-if="!keys.length">暂无密钥</p>
    <ul v-else ref="keyList" class="key-list">
      <li v-for="key in keys" :key="key.id">
        <span>{{key.label}}<small v-if="confirming === key.id && revokeFailed" role="alert">撤销失败，请重试</small></span>
        <div class="key-actions">
          <button :disabled="busy" @click="toggleRevoke(key.id)">
            {{ confirming === key.id ? '取消' : '撤销' }}
          </button>
          <button v-if="confirming === key.id" :aria-disabled="busy" @click="revoke(key.id)">确认撤销</button>
        </div>
      </li>
    </ul>
  </template>
  <details class="connection">
    <summary>连接阅读器</summary>
    <dl>
      <dt>OPDS 2.0</dt><dd><a :href="catalogURL">{{catalogURL}}</a><p>用户名用账号邮箱，密码用 API 密钥。</p></dd>
      <dt>KOReader</dt><dd><code>{{syncURL}}</code><p>用户名用 API 密钥，密码可填任意值。文档匹配选“文件内容”。</p></dd>
      <dt>Mihon</dt><dd><code>{{serverURL}}</code><p>在 Komga 扩展中填写此地址和 API 密钥。</p></dd>
      <dt>API 请求头</dt><dd><code>X-API-Key</code></dd>
    </dl>
  </details>
</section>
</template>
<style scoped>
.key-page {max-width: 52rem}
.key-page h1 {margin-bottom: 24px}
.key-form, .key-actions {display: flex; align-items: end; gap: 8px}
.key-form label {flex: 1; min-width: 0}
.key-page label {display: grid; gap: 6px}
.key-page input {width: 100%; font: inherit}
.new-key {display: grid; gap: 12px; background: #262626; padding: 16px; margin-top: 16px; border-radius: 6px}
.key-list {list-style: none; margin: 16px 0; padding: 0}
.key-list li {display: flex; align-items: center; justify-content: space-between; gap: 12px; border-bottom: 1px solid #404040; padding: 10px 0}
.key-list li span, .connection dd {overflow-wrap: anywhere}
.key-list small {display: block}
.key-list button {white-space: nowrap}
.connection {margin-top: 24px}
.connection summary {cursor: pointer; padding: 8px 0}
.connection dl {margin: 12px 0; grid-template-columns: auto minmax(0,1fr)}
.connection p {margin: 6px 0 0}
.connection a {text-decoration: underline}
@media (max-width: 600px) {
  .connection dl {
    grid-template-columns: minmax(0, 1fr);
    row-gap: 4px;
  }
  .connection dd + dt {margin-top: 12px}
}
</style>
