<script setup lang="ts">
import {ChevronLeft as PageBack, ChevronRight as PageNext} from '@lucide/vue'
import {computed, nextTick, onBeforeUnmount, ref} from 'vue'
import {libraries} from './library'
import {saveReadList} from './readlists'

const emit = defineEmits<{created: [id:number]}>()
interface Candidate {id:string; title:string; source:string; libraryId:string}
interface Entry {series:string; number:string; fileName:string; candidates:Candidate[]}
function entryLabel(entry: Entry, index: number) {
  const volume = [entry.series.trim(), entry.number.trim()].filter(Boolean).join(' ')
  const filename = entry.fileName.trim().split(/[\\/]/).pop()
  return volume || filename || `条目 ${index + 1}`
}

const entries = ref<Entry[]>()
const selections = ref<string[]>([])
const pageSize = 50
const page = ref(1)
const pages = computed(() => Math.ceil((entries.value?.length ?? 0) / pageSize))
const firstIndex = computed(() => (page.value - 1) * pageSize)
const visibleRows = computed(() => entries.value?.slice(firstIndex.value, firstIndex.value + pageSize)
  .map((entry, offset) => ({entry, index: firstIndex.value + offset})) ?? [])

function turnPage(step: number) {
  if (!busy.value) page.value = Math.min(pages.value, Math.max(1, page.value + step))
}
const unmatched = computed(() => entries.value?.flatMap((entry, index) =>
  entry.candidates.length === 0 && selections.value[index] === '' ? [index] : []
) ?? [])

const nameInput = ref<HTMLInputElement>()
const fileInput = ref<HTMLInputElement>()
const previewForm = ref<HTMLFormElement>()

function skipUnmatched(event: MouseEvent) {
  for (const index of unmatched.value) selections.value[index] = 'skip'
  if (event.detail === 0) nameInput.value?.focus()
}

const name = ref(''), error = ref(''), busy = ref(false)
defineExpose({busy})
const libraryNames = computed(() => new Map(libraries.value.map(library => [library.id, library.name])))
const books = computed(() => selections.value.filter(id => id && id !== 'skip'))
const duplicateRows = computed(() => {
  const seen = new Set<string>()
  const rows = new Set<number>()
  selections.value.forEach((id, index) => {
    if (!id || id === 'skip') return
    if (seen.has(id)) rows.add(index)
    seen.add(id)
  })
  return rows
})
const duplicate = computed(() => duplicateRows.value.size > 0)
const unresolvedIndex = computed(() => selections.value.indexOf(''))
const firstDuplicateIndex = computed(() => duplicateRows.value.values().next().value)

async function focusEntry(index: number | undefined) {
  if (index === undefined || index < 0) return
  page.value = Math.floor(index / pageSize) + 1
  await nextTick()
  previewForm.value?.querySelector<HTMLSelectElement>(`select[data-entry-index="${index}"]`)?.focus()
}
let pending: AbortController | undefined
let mounted = true
onBeforeUnmount(() => { mounted = false; pending?.abort() })

function cancelPreview() {
  entries.value = undefined
  selections.value = []
  name.value = ''
  error.value = ''
  fileInput.value?.focus()
}

async function preview(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  error.value = ''
  entries.value = undefined
  busy.value = true
  const controller = new AbortController()
  pending = controller
  try {
    const response = await fetch('/api/readlists/cbl-preview', {method:'POST', body:file, signal:controller.signal})
    if (!response.ok) throw Error((await response.text()).trim() || '无法读取书单')
    const result: {name:string; entries:Entry[]} = await response.json()
    if (controller.signal.aborted) return
    page.value = 1
    name.value = result.name
    selections.value = result.entries.map(entry => entry.candidates.length === 1 ? entry.candidates[0]!.id : '')
    entries.value = result.entries
  } catch (cause) {
    if (!controller.signal.aborted) error.value = cause instanceof Error ? cause.message : '无法读取书单'
  } finally {
    if (!controller.signal.aborted) busy.value = false
  }
}

async function confirm() {
  if (busy.value || !name.value.trim() || !books.value.length || duplicate.value || unresolvedIndex.value >= 0) return
  busy.value = true
  error.value = ''
  try {
    const list = await saveReadList({id:0, revision:0, name:name.value, books:books.value})
    if (mounted) emit('created', list.id)
  } catch (cause) {
    if (mounted) error.value = cause instanceof Error ? cause.message : '导入失败'
  } finally {
    if (mounted) busy.value = false
  }
}
</script>

<template>
  <label class="import-field">导入 ComicRack 书单 <input ref="fileInput" type="file" accept=".cbl" :disabled="busy" @change="preview"></label>
  <p v-if="error" role="alert">{{ error }}</p>
  <form ref="previewForm" class="import-preview" v-if="entries" @submit.prevent="confirm">
    <label class="import-field">导入名称 <input ref="nameInput" v-model="name" required :disabled="busy"></label>
    <button v-if="unmatched.length" type="button" :disabled="busy" @click="skipUnmatched">
      跳过 {{ unmatched.length }} 个未匹配条目
    </button>
    <div v-if="pages > 1" class="actions import-pagination" role="group" aria-label="导入预览分页">
      <button type="button" :disabled="busy" :aria-disabled="page === 1" @click="turnPage(-1)" aria-label="上一页" title="上一页" data-page-step><PageBack :size="19" aria-hidden="true"/></button>
      <span role="status">第 {{ page }} / {{ pages }} 页</span>
      <button type="button" :disabled="busy" :aria-disabled="page === pages" @click="turnPage(1)" aria-label="下一页" title="下一页" data-page-step><PageNext :size="19" aria-hidden="true"/></button>
    </div>
    <ol :start="firstIndex + 1">
      <li v-for="{entry, index} in visibleRows" :key="index">
        <label class="import-field">{{ entryLabel(entry, index) }}
          <select :data-entry-index="index" v-model="selections[index]" :disabled="busy"
            :aria-invalid="duplicateRows.has(index) || undefined"
            :aria-describedby="duplicateRows.has(index) ? `import-duplicate-${index}` : undefined">
            <option value="" disabled>{{ entry.candidates.length ? '选择卷册' : '未找到卷册' }}</option>
            <option v-for="candidate in entry.candidates" :key="candidate.id" :value="candidate.id">{{ candidate.title }} · {{ libraryNames.get(candidate.libraryId) ?? `书库 ${candidate.libraryId}` }} / {{ candidate.source }}</option>
            <option value="skip">跳过</option>
          </select>
        </label>
        <small v-if="duplicateRows.has(index)" :id="`import-duplicate-${index}`">此卷册已在前面的条目中选中。</small>
      </li>
    </ol>
    <div v-if="duplicate" class="actions">
      <p role="alert">同一卷册只能导入一次。</p>
      <button type="button" :disabled="busy" @click="focusEntry(firstDuplicateIndex)">定位重复条目</button>
    </div>
    <div class="actions">
    <button v-if="pages > 1 && unresolvedIndex >= 0" type="button" :disabled="busy" @click="focusEntry(unresolvedIndex)">定位待处理条目</button>
    <button class="primary" :disabled="busy || !name.trim() || !books.length || duplicate || unresolvedIndex >= 0">创建书单</button>
    <button type="button" :disabled="busy" @click="cancelPreview">取消</button>
    </div>
  </form>
</template>

<style scoped>
.import-preview {
  margin-block: 1rem;
}
.import-pagination { margin-block: .75rem; }
.import-pagination button[aria-disabled="true"] { opacity: .45; cursor: default; }
.import-preview ol {
  padding-inline-start: 1.5rem;
}
.import-preview li + li {
  margin-top: .75rem;
}
.import-field {
  display: grid;
  gap: .35rem;
  max-width: 32rem;
  overflow-wrap: anywhere;
}
.import-field :is(input, select) {
  width: 100%;
  min-width: 0;
  max-width: 100%;
}
</style>
