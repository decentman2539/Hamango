<script setup lang="ts">
import {ref} from 'vue'
import {coverURL,refreshCover,type Book} from './library'

const props = defineProps<{book:Book}>()
const editing = ref(false)
const page = ref<number>(1)
const saving = ref(false)
const error = ref('')

async function save() {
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
    editing.value = false
  } catch {
    error.value = '封面保存失败，请重试'
  } finally {
    saving.value = false
  }
}
</script>
<template>
  <button v-if="!editing" @click="editing=true">选择封面</button>
  <form v-else class="cover-picker" @submit.prevent="save">
    <label>封面页码 <input type="number" min="1" :max="book.pages" required v-model.number="page"></label>
    <img v-if="page>=1 && page<=book.pages" :src="coverURL(book)+'&page='+page" alt="所选页面预览">
    <div class="actions"><button :disabled="saving">保存封面</button><button type="button" @click="editing=false">取消</button></div>
    <p v-if="error" role="alert">{{error}}</p>
  </form>
</template>
<style scoped>
.cover-picker{display:grid;gap:8px;margin-top:12px}.cover-picker input{width:6em}.cover-picker img{max-height:150px;max-width:100%}
</style>
