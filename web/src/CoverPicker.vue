<script setup lang="ts">
import CoverCandidateList from './CoverCandidateList.vue'
import RenderedImage from './RenderedImage.vue'
import {computed, nextTick, ref, watch} from 'vue'
import {coverURL,refreshCover,type Book} from './library'

import type {pageOrder} from './bookDetail'

const props = defineProps<{book:Book;order:ReturnType<typeof pageOrder>}>()
const editing = ref(false)
const chooseButton = ref<HTMLButtonElement>()
const pageInput = ref<HTMLInputElement>()
const page = ref<number>(1)
const saving = ref(false)
const error = ref('')

const attempt = ref(0)
const preview = computed(() => {
  if (!editing.value || !Number.isInteger(page.value) || page.value < 1 || page.value > props.order.count) return ''
  return coverURL(props.book) + '&page=' + props.order.physical(page.value) + '&attempt=' + attempt.value
})
const previewState = ref<'loading' | 'ready' | 'failed'>('loading')
watch(preview, () => {
  previewState.value = 'loading'
  error.value = ''
}, {flush: 'sync'})

const candidates = ref<{id:number; selected:boolean}[]>([])
const candidateURL = computed(() => `/api/books/${props.book.id}/cover-candidates`)
async function loadCandidates() {
  const response = await fetch(candidateURL.value)
  if (!response.ok) throw Error()
  candidates.value = await response.json()
}
async function changeCandidate(id: number, method: 'PUT' | 'DELETE') {
  saving.value = true
  error.value = ''
  try {
    const response = await fetch(`${candidateURL.value}/${id}`, {method})
    if (!response.ok) throw Error()
    refreshCover(props.book)
    await loadCandidates()
  } catch {
    error.value = '无法更新封面，请重试'
  } finally {
    saving.value = false
  }
}

async function openEditor() {
  editing.value = true
  await nextTick()
  pageInput.value?.focus()
  try { await loadCandidates() } catch { error.value = '无法读取上传的封面' }
}

function retryPreview() {
  attempt.value++
  pageInput.value?.focus()
}

async function closeEditor() {
  editing.value = false
  await nextTick()
  chooseButton.value?.focus()
}

async function save() {
  if (saving.value || !preview.value || previewState.value !== 'ready') return
  await writeCover('PUT', JSON.stringify(props.order.physical(page.value)))
}

function upload(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (file) void writeCover('POST', file)
}

async function writeCover(method: 'PUT' | 'POST', body: string | File) {
  if (saving.value) return
  saving.value = true
  error.value = ''
  try {
    const response = await fetch('/api/books/'+props.book.id+'/cover', {
      method,
      headers: {'Content-Type': method === 'PUT' ? 'application/json' : 'application/octet-stream'},
      body,
    })
    if (!response.ok) {
      error.value = response.status < 500 ? (await response.text()).trim() : '封面保存失败，请重试'
      return
    }
    refreshCover(props.book)
    await closeEditor()
  } catch {
    error.value = '封面保存失败，请重试'
  } finally {
    saving.value = false
  }
}
</script>
<template>
  <button v-if="!editing" ref="chooseButton" @click="openEditor">选择封面</button>
  <form v-else class="cover-picker" @submit.prevent="save">
    <label>封面页码 <input ref="pageInput" type="number" min="1" :max="order.count" required :disabled="saving" v-model.number="page"></label>
    <p v-if="preview && previewState === 'failed'" role="alert">无法加载预览 <button type="button" @click="retryPreview">重试</button></p>
    <RenderedImage v-else-if="preview" :key="preview" :src="preview" alt="所选页面预览"
      @load="previewState='ready'" @error="previewState='failed'"/>
    <div class="actions"><button :disabled="saving || !preview || previewState !== 'ready'">保存封面</button><button type="button" :disabled="saving" @click="closeEditor">取消</button></div>
    <label>上传封面 <input class="cover-upload" type="file" accept="image/jpeg,image/png,image/webp,image/gif" :disabled="saving" @change="upload"></label>
    <CoverCandidateList :candidates="candidates" :busy="saving" :image-url="id => candidateURL+'/'+id"
      image-label="上传封面" @change="changeCandidate"/>
    <button type="button" :disabled="saving" @click="writeCover('PUT', '1')">恢复默认封面</button>
    <p v-if="error" role="alert">{{error}}</p>
  </form>
</template>
<style scoped>
.cover-picker{display:grid;gap:8px;margin-top:12px}.cover-picker input[type=number]{width:6em}.cover-upload{max-width:100%}.cover-picker img{max-height:150px;max-width:100%}
</style>
