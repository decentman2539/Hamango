<script setup lang="ts">
import {onUnmounted, ref} from 'vue'
import {message, type Book} from './library'
import {user} from './session'

const props = defineProps<{book: Book}>()
const emit = defineEmits<{saved: []}>()
const editing = ref(false)
const saving = ref(false)
const draft = ref('')
const error = ref('')
let active = true
onUnmounted(() => { active = false })
function editTags() {
  error.value = ''
  draft.value = props.book.tags.join('\n')
  editing.value = true
}
async function saveTags() {
  const current = props.book
  if (saving.value) return
  error.value = ''
  saving.value = true
  try {
    const tags = new Set(draft.value.split('\n').map(tag => tag.trim()).filter(Boolean))
    const original = new Set(current.tags)
    const add = [...tags].filter(tag => !original.has(tag))
    const remove = [...original].filter(tag => !tags.has(tag))
    const response = await fetch('/api/books/' + current.id + '/tags', {
      method: 'PATCH', headers: {'Content-Type':'application/json'}, body: JSON.stringify({add, remove})
    })
    if (!response.ok) throw Error()
    if (active) emit('saved')
  } catch {
    if (active) error.value = '标签保存失败，请重试'
    else message.value = `《${current.title}》的标签保存失败`
  }
  finally { saving.value = false }
}
</script>

<template>
<section v-if="book.tags.length || user?.admin" class="metadata">
  <h2>标签</h2>
  <form v-if="editing" @submit.prevent="saveTags">
    <label>每行一个标签<textarea rows="5" v-model="draft" :disabled="saving"></textarea></label>
    <p v-if="error" role="alert">{{error}}</p>
    <button :disabled="saving">保存</button> <button type="button" :disabled="saving" @click="editing=false">取消</button>
  </form>
  <template v-else>
    <span v-for="tag in book.tags" :key="tag" class="chip">{{tag}}</span>
    <button v-if="user?.admin" @click="editTags">编辑标签</button>
  </template>
</section>
</template>
