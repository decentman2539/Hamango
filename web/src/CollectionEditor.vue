<script setup lang="ts">
import {computed, nextTick, ref, shallowRef, watch} from 'vue'
import {ChevronLeft, ChevronRight, Folders, Search, Trash2} from '@lucide/vue'
import AdminDialog from './AdminDialog.vue'
import {collectionPageSize as pageSize, folderCover, folderName, type CollectionDraft, type FolderRef} from './CollectionData'
import LoadingIndicator from './LoadingIndicator.vue'
import {cardSeries, cardSubtitles, completedScan, coverURL, seriesPath} from './library'
import {vNearbyCover} from './nearbyCover'
import {accountError, connectionError, user} from './session'
import {loadSeriesPage, loadShelfPage, type ShelfCard} from './shelfPages'
import {appendRequest, type ListSummary} from './readlists'

const props = defineProps<{draft:CollectionDraft | ListSummary}>()
const list = 'count' in props.draft ? props.draft : undefined
const emit = defineEmits<{dismiss:[]; saved:[key?:string | number]; conflict:[reason:string]}>()
const folders = 'series' in props.draft
const subject = folders ? '系列' : '卷册'
const name = ref(props.draft.name)
const busy = ref(false), confirming = ref(false), saveError = ref('')
const searched = ref(''), term = ref(''), showingSelected = ref(false)
const searchPage = ref(1), selectedPage = ref(1)
const page = computed(() => showingSelected.value ? selectedPage.value : searchPage.value)
const pageTotal = ref(0), loading = ref(false), failed = ref(false), attempt = ref(0)
const waiting = computed(() => loading.value || (!showingSelected.value && searched.value.trim() !== term.value))
const pages = computed(() => Math.max(1, Math.ceil(pageTotal.value / pageSize)))
const panel = ref<HTMLElement>(), toggleButton = ref<HTMLButtonElement>()
const selected = ref(new Map<string, FolderRef | undefined>())
if ('series' in props.draft) {
  for (const member of props.draft.series) selected.value.set(seriesPath(member), member)
} else if ('books' in props.draft) {
  for (const id of props.draft.books) selected.value.set(id, undefined)
}

interface Choice { key:string; title:string; cover?:string; subtitle?:string; folder?:FolderRef; book?:ShelfCard }
const choices = shallowRef<Choice[]>([])
function folderChoice(member:FolderRef): Choice {
  const folder = {libraryId:member.libraryId, series:member.series}
  return {key:seriesPath(folder), title:folderName(folder), cover:folderCover(folder), folder}
}
function bookChoices(books:ShelfCard[]) {
  const labels = cardSubtitles(books, cardSeries)
  return books.map(book => ({key:book.id, title:book.title, cover:coverURL(book), subtitle:labels.get(book), book}))
}

// Preserve selection order across search pages. Only fetch missing cards for the visible selection.
const knownBooks = new Map<string, ShelfCard>()
const selectedKeys = computed(() => {
  if (!showingSelected.value) return
  const start = (selectedPage.value - 1) * pageSize
  return Array.from(selected.value.keys()).slice(start, start + pageSize)
})
async function selectedChoices(keys:string[], signal:AbortSignal) {
  if (folders) return keys.map(key => folderChoice(selected.value.get(key)!))
  const params = new URLSearchParams()
  for (const id of keys) if (!knownBooks.has(id)) params.append('id', id)
  if (params.size) {
    const response = await fetch('/api/shelf/cards?' + params, {signal})
    if (!response.ok) throw Error()
    const books: ShelfCard[] = await response.json()
    signal.throwIfAborted()
    for (const book of books) knownBooks.set(book.id, book)
  }
  const items = bookChoices(keys.flatMap(id => knownBooks.get(id) ?? []))
  const byId = new Map(items.map(item => [item.key, item]))
  return keys.map(key => byId.get(key) ?? {key, title:'已移出书库'})
}

watch(searched, (value, _, cleanup) => {
  const timer = window.setTimeout(() => {
    searchPage.value = 1
    term.value = value.trim()
  }, 180)
  cleanup(() => clearTimeout(timer))
})
watch(completedScan, () => knownBooks.clear())
let focusIndex = 0
function turnPage(next:number) {
  focusIndex = 0
  panel.value?.focus({preventScroll:true})
  if (showingSelected.value) selectedPage.value = next
  else searchPage.value = next
}
function toggle(choice:Choice, index:number) {
  if (selected.value.has(choice.key)) {
    if (showingSelected.value) {
      focusIndex = index
      panel.value?.focus({preventScroll:true})
    }
    selected.value.delete(choice.key)
    knownBooks.delete(choice.key)
  } else {
    selected.value.set(choice.key, choice.folder)
    if (choice.book) knownBooks.set(choice.key, choice.book)
  }
}
watch([term, page, selectedKeys, attempt, completedScan], async ([q, current, keys], previous, cleanup) => {
  const controller = new AbortController()
  const {signal} = controller
  cleanup(() => controller.abort())
  loading.value = true
  failed.value = false
  try {
    if (!user.value) throw Error()
    if (keys) {
      pageTotal.value = selected.value.size
      if (current > pages.value) {
        selectedPage.value = pages.value
        return
      }
      const picked = await selectedChoices(keys, signal)
      if (signal.aborted) return
      choices.value = picked
    } else {
      const params = new URLSearchParams({q,page:String(current)})
      if (list) params.set('excludeList',String(list.id))
      const query = params.toString()
      if (folders) {
        const data = await loadSeriesPage(user.value.id, query, signal)
        if (signal.aborted) return
        choices.value = data.items.map(folderChoice)
        pageTotal.value = data.total
      } else {
        const data = await loadShelfPage(user.value.id, query, signal)
        if (signal.aborted) return
        choices.value = bookChoices(data.items)
        pageTotal.value = data.total
      }
      if (current > pages.value) searchPage.value = pages.value
    }
  } catch {
    if (!signal.aborted) failed.value = true
  } finally {
    if (!signal.aborted) {
      loading.value = false
      await nextTick()
      const field = panel.value
      if (field && !signal.aborted) {
        if (previous[0] !== q || previous[1] !== current || !!previous[2] !== !!keys) field.scrollTop = 0
        if (document.activeElement === field) {
          const inputs = field.querySelectorAll<HTMLInputElement>('input[type=checkbox]')
          const next = inputs[Math.min(focusIndex, inputs.length - 1)] ?? field.querySelector('button') ?? toggleButton.value
          next?.focus()
        }
      }
    }
  }
}, {immediate:true})

async function submit(remove = false) {
  if (busy.value) return
  saveError.value = ''
  busy.value = true
  const {id, revision} = props.draft
  const root = folders ? '/api/collections' : '/api/manual-series'
  const members = folders ? {series:[...selected.value.values()]} : {books:[...selected.value.keys()]}
  try {
    if (list && !selected.value.size) return
    const response = list ? await appendRequest(list, [...selected.value.keys()]) : remove
      ? await fetch(root + '/' + id + '?revision=' + revision, {method:'DELETE'})
      : await fetch(root, {method:'POST', headers:{'Content-Type':'application/json'},
        body:JSON.stringify({id, revision, name:name.value.trim(), ...members})})
    if (!response.ok) {
      const reason = await accountError(response)
      if (response.status === 409) emit('conflict', reason)
      else saveError.value = reason
      return
    }
    emit('saved', list ? list.id : remove ? undefined : (await response.json()).id)
  } catch {
    saveError.value = connectionError
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <AdminDialog class="collection-editor" :title="list ? '添加漫画 · ' + list.name : draft.id ? '编辑合集' : '创建合集'" :busy="busy" @dismiss="emit('dismiss')">
    <form class="list-editor" @submit.prevent="!confirming && submit()">
      <div class="fields">
        <input v-if="!list" v-model="name" autofocus required aria-label="合集名称" placeholder="合集名称" :disabled="busy">
        <div class="picker-tools">
          <label class="search">
            <Search :size="17" aria-hidden="true"/>
            <input type="search" :autofocus="!!list" v-model="searched" :aria-label="'搜索' + subject" :placeholder="'搜索' + subject"
              :disabled="busy" @focus="showingSelected = false" @keydown.enter.prevent>
          </label>
          <button type="button" ref="toggleButton" :aria-pressed="showingSelected" :disabled="busy" @click="showingSelected = !showingSelected">
            已选 {{ selected.size }}
          </button>
        </div>
      </div>
      <div ref="panel" class="picker-body" role="group" :aria-label="showingSelected ? '已选' + subject : '选择' + subject" tabindex="-1">
        <p class="empty-state" v-if="waiting"><LoadingIndicator inline :label="'正在加载' + subject"/></p>
        <p class="empty-state" v-else-if="failed" role="alert">无法读取{{ subject }} <button type="button" @click="panel?.focus(); attempt++">重试</button></p>
        <p class="empty-state" v-else-if="!choices.length">{{ showingSelected ? '尚未选择' + subject : '没有匹配的' + subject }}</p>
        <div v-else class="picker-grid">
          <label class="choice" v-for="(choice, index) in choices" :key="choice.key" :title="choice.title" :class="{checked:selected.has(choice.key)}">
            <img v-if="choice.cover" v-nearby-cover="choice.cover" alt="">
            <span v-else class="missing"><Folders :size="24" aria-hidden="true"/></span>
            <span class="labels">
              <strong class="card-title">{{ choice.title }}</strong>
              <small class="truncate" v-if="choice.subtitle">{{ choice.subtitle }}</small>
            </span>
            <input type="checkbox" :disabled="busy" :checked="selected.has(choice.key)" @change="toggle(choice, index)">
          </label>
        </div>
      </div>
      <div class="footer">
        <div class="turn-page" v-if="pages > 1 && !failed && !waiting">
          <button type="button" data-page-step aria-label="上一页" title="上一页" :disabled="busy || loading || page === 1" @click="turnPage(page - 1)">
            <ChevronLeft :size="19" aria-hidden="true"/>
          </button>
          <span>第 {{ page }} / {{ pages }} 页</span>
          <button type="button" data-page-step aria-label="下一页" title="下一页" :disabled="busy || loading || page === pages" @click="turnPage(page + 1)">
            <ChevronRight :size="19" aria-hidden="true"/>
          </button>
        </div>
        <p v-if="saveError" role="alert">{{ saveError }}</p>
        <div class="actions">
          <template v-if="confirming">
            <span class="delete-prompt">删除此合集？</span>
            <button type="button" :disabled="busy" @click="confirming = false">取消</button>
            <button type="button" class="danger" :disabled="busy" @click="submit(true)">确认删除</button>
          </template>
          <template v-else>
            <button v-if="draft.id && !list" type="button" class="remove" :disabled="busy" aria-label="删除合集" title="删除合集" @click="confirming = true">
              <Trash2 :size="17" aria-hidden="true"/><span>删除合集</span>
            </button>
            <button type="button" :disabled="busy" @click="emit('dismiss')">取消</button>
            <button class="primary" :disabled="busy || !name.trim() || (!folders && !selected.size)">{{ busy ? '保存中' : list ? '加入书单' : '保存合集' }}</button>
          </template>
        </div>
      </div>
    </form>
  </AdminDialog>
</template>

<style scoped>
dialog.collection-editor {width:min(914px, calc(100% - 24px)); max-width:none; max-height:calc(100dvh - 24px)}
.collection-editor :deep(h2) {overflow:hidden; text-overflow:ellipsis; white-space:nowrap}
.list-editor {display:grid; grid-template-rows:auto minmax(108px, 1fr) auto; height:min(684px, calc(100dvh - 96px))}
.fields, .footer {padding:12px 18px; display:flex; flex-wrap:wrap; gap:10px}
.fields {border-bottom:1px solid var(--border-subtle)}
.fields input {width:100%; min-width:0; height:40px}
.fields > input {flex:1 1 215px}
.picker-tools {display:flex; align-items:center; flex:1.15 1 265px; min-width:0; gap:8px}
.picker-tools button {flex:none; min-width:80px}
.picker-tools [aria-pressed=true] {background:var(--accent-soft); color:var(--accent-hover); border-color:var(--accent)}
.search {display:flex; align-items:center; position:relative; flex:1; min-width:0}
.search input {padding-left:36px}
.search svg {position:absolute; left:11px; color:var(--text-muted); pointer-events:none}
.picker-body {overflow:auto; overscroll-behavior:contain; outline:0; padding:12px 18px; background:var(--bg-canvas)}
.picker-grid {display:grid; grid-template-columns:repeat(auto-fill, minmax(236px, 1fr)); gap:9px}
.choice {display:flex; align-items:center; gap:10px; min-width:0; padding:6px 10px 6px 6px; background:var(--bg-surface); border-radius:var(--radius-md); border:1px solid var(--border-subtle); cursor:pointer}
.choice:hover {background:var(--bg-hover)}
.choice.checked {background:var(--accent-soft); border-color:var(--accent)}
.choice:focus-within {outline:2px solid var(--accent); outline-offset:2px}
.choice img, .missing {flex:none; width:52px; aspect-ratio:2/3; object-fit:cover; background:var(--bg-input); border-radius:var(--radius-sm)}
.missing {display:grid; place-items:center; color:var(--text-muted)}
.choice strong {font-size:14px; font-weight:500; line-height:1.45; -webkit-line-clamp:3}
.labels {min-width:0; flex:1}
.labels small {display:block; color:var(--text-secondary); margin-top:3px}
.choice input {width:18px; height:18px; margin:0; flex:none; cursor:pointer; accent-color:var(--accent)}
.footer {justify-content:space-between; align-items:center; border-top:1px solid var(--border-subtle)}
.turn-page {display:flex; align-items:center; gap:8px; font-size:14px; color:var(--text-secondary); font-variant-numeric:tabular-nums}
.actions {gap:8px; margin-left:auto}
.remove, .danger {color:var(--danger)}
.remove {background:transparent; border-color:transparent}
.footer p {flex-basis:100%; margin:0; color:var(--danger)}
@media (max-width:650px) {
  .fields, .footer, .picker-body {padding:10px 12px}
  .fields, .footer {gap:8px}
  .actions {flex:1 0 100%; justify-content:flex-end}
  .actions button {padding:8px 10px}
  .turn-page {margin-inline:auto}
  .remove, .delete-prompt {margin-right:auto}
  .choice img, .missing {width:44px}
  .picker-grid {grid-template-columns:repeat(auto-fill, minmax(min(100%, 210px), 1fr))}
}
@media (max-width:380px) {
  .remove span {display:none}
}
</style>
