<script setup lang="ts">
import RenderedImage from './RenderedImage.vue'
import {computed, nextTick, ref, watch} from 'vue'
import {coverURL,refreshCover,type Book} from './library'

const props = defineProps<{book:Book}>()
const editing = ref(false)
const chooseButton = ref<HTMLButtonElement>()
const pageInput = ref<HTMLInputElement>()
const page = ref<number>(1)
const saving = ref(false)
const error = ref('')

const attempt = ref(0)
const preview = computed(() => {
  if (!editing.value || !Number.isInteger(page.value) || page.value < 1 || page.value > props.book.pages) return ''
  return coverURL(props.book) + '&page=' + page.value + '&attempt=' + attempt.value
})
const previewState = ref<'loading' | 'ready' | 'failed'>('loading')
watch(preview, () => {
  previewState.value = 'loading'
  error.value = ''
}, {flush: 'sync'})

async function openEditor() {
  editing.value = true
  await nextTick()
  pageInput.value?.focus()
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
  saving.value = true
  error.value = ''
  try {
    const response = await fetch('/api/books/'+props.book.id+'/cover', {
      method: 'PUT',
      headers: {'Content-Type':'application/json'},
      body: JSON.stringify(page.value)
    })
    if (!response.ok) throw Error('无法保存所选封面')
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
    <label>封面页码 <input ref="pageInput" type="number" min="1" :max="book.pages" required :disabled="saving" v-model.number="page"></label>
    <p v-if="preview && previewState === 'failed'" role="alert">无法加载预览 <button type="button" @click="retryPreview">重试</button></p>
    <RenderedImage v-else-if="preview" :key="preview" :src="preview" alt="所选页面预览"
      @load="previewState='ready'" @error="previewState='failed'"/>
    <div class="actions"><button :disabled="saving || !preview || previewState !== 'ready'">保存封面</button><button type="button" :disabled="saving" @click="closeEditor">取消</button></div>
    <p v-if="error" role="alert">{{error}}</p>
  </form>
</template>
<style scoped>
.cover-picker{display:grid;gap:8px;margin-top:12px}.cover-picker input{width:6em}.cover-picker img{max-height:150px;max-width:100%}
</style>
