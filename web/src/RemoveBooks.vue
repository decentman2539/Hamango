<script setup lang="ts">
import {computed, onBeforeUnmount, ref} from 'vue'
import {Trash2} from '@lucide/vue'
import {useRoute} from 'vue-router'
import AdminDialog from './AdminDialog.vue'
import {folderName, type FolderRef} from './CollectionData'
import {message} from './library'
import {user} from './session'
import {previewRemoval, removeBooks, RemovalChanged} from './bookEdits'

const props = defineProps<{
  books?:{id:string; title:string}[]
  series?:FolderRef[]
  label:string
  disabled?:boolean
  iconOnly?:boolean
}>()
const emit = defineEmits<{removed:[count:number]; confirming:[open:boolean]}>()
const route = useRoute()
const busy = ref(false)
const error = ref('')
const preview = ref<{count:number; revision?:string}>()
const pending = ref<{books:string[]; series:FolderRef[]; names:string[]}>()
const total = computed(()=>preview.value?.count)
let request:AbortController | undefined
function dismiss() {
  request?.abort()
  if (pending.value) emit('confirming',false)
  pending.value = undefined
  preview.value = undefined
  error.value = ''
}
onBeforeUnmount(dismiss)
async function ask() {
  emit('confirming',true)
  const {books=[],series=[]} = props
  pending.value = {
    books:books.map(b=>b.id),
    series:series.map(({libraryId,series})=>({libraryId,series})),
    names:[...series.map(folderName),...books.map(b=>b.title)]
  }
  await check()
}
async function check() {
  if (!pending.value) return
  const {books,series} = pending.value
  error.value = ''
  if (!series.length && books.length===1) {
    preview.value = {count:1}
    return
  }
  request = new AbortController()
  const {signal} = request
  try {
    const data = await previewRemoval({books,series},signal)
    if (!signal.aborted) preview.value = data
  } catch (cause) {
    if (!signal.aborted) error.value = cause instanceof Error ? cause.message : '无法核对漫画，请重试'
  }
}
async function confirm() {
  if (busy.value || !pending.value || !preview.value) return
  const {books, series} = pending.value
  const {count, revision} = preview.value
  const owner = user.value, path = route.fullPath
  busy.value = true
  error.value = ''
  try {
    await removeBooks({books, series}, revision)
    if (owner !== user.value) return
    message.value = '已从书库移出 '+count+' 卷'
    if (!pending.value || path !== route.fullPath) return
    dismiss()
    emit('removed',count)
  } catch (cause) {
    if (cause instanceof RemovalChanged) preview.value = undefined
    error.value = cause instanceof Error ? cause.message : '删除失败，请重试'
  } finally { busy.value = false }
}
</script>

<template>
  <button v-if="user?.admin" type="button" class="remove-books" :disabled="busy || disabled"
    :aria-label="label" :title="label" @click="ask">
    <Trash2 :size="17" aria-hidden="true"/><span v-if="!iconOnly">删除</span>
  </button>
  <Teleport to="body">
    <AdminDialog v-if="pending" title="删除漫画" :busy="busy" @dismiss="dismiss">
      <div class="content">
        <strong v-if="total">从书库移出 {{total}} 卷漫画？</strong>
        <strong v-else-if="!error">正在核对卷数…</strong>
        <ul><li v-for="(name,i) in pending.names" :key="i">{{name}}</li></ul>
        <p v-if="pending.series.length" class="warning">将移出所选系列的全部在线卷册，包括其他页和筛选外的卷册。</p>
        <p>所有读者都将看不到这些漫画。原文件和阅读进度会保留，可在「管理书库」选中书库后从「已移出」恢复。</p>
        <p v-if="error" role="alert">{{error}}</p>
        <footer>
          <button :disabled="busy" @click="dismiss">取消</button>
          <button v-if="error && !preview" @click="check">重新核对</button>
          <button v-else class="confirm" :disabled="busy || !total" @click="confirm"><Trash2 :size="16" aria-hidden="true"/>{{busy?'删除中…':'确认删除'}}</button>
        </footer>
      </div>
    </AdminDialog>
  </Teleport>
</template>

<style scoped>
button.remove-books {color:var(--error)}
button.remove-books:hover:not(:disabled) {background:color-mix(in srgb,var(--error) 12%,var(--bg-surface));color:var(--error)}
.content {padding:18px;display:grid;gap:12px;font-size:14px}
strong {font-size:16px}
ul {max-height:min(24dvh,180px);overflow:auto;list-style:none;padding:8px 12px;margin:0;background:var(--bg-input);border-radius:var(--radius-sm)}
li {padding-block:3px}
p {margin:0}
.warning {color:var(--accent)}
[role=alert] {color:var(--error)}
footer {display:flex;justify-content:flex-end;gap:10px;margin-top:4px}
button.confirm {background:#c73042;color:white}
button.confirm:hover:not(:disabled) {background:#ab2535}
</style>
