<script setup lang="ts">
import CoverPicker from './CoverPicker.vue'
import BookMetadata from './BookMetadata.vue'
import {user} from "./session"
import {computed,ref,watch} from 'vue'
import {useRoute} from 'vue-router'
import {books,libraries,coverURL,seriesPath,message} from './library'
const route=useRoute()
const book=computed(()=>books.value.find(b=>b.id===route.params.id))
const siblings=computed(()=>books.value.filter(b=>b.libraryId===book.value?.libraryId && b.series===book.value?.series))
const index=computed(()=>siblings.value.findIndex(b=>b.id===book.value?.id))

const editing = ref(false)
const saving = ref(false)
const draft = ref('')
watch(book, () => { editing.value = false })
function editTags() {
  draft.value = book.value?.tags.join('\n') ?? ''
  editing.value = true
}
async function saveTags() {
  const current = book.value
  if (!current) return
  saving.value = true
  try {
    const tags = [...new Set(draft.value.split('\n').map(tag => tag.trim()).filter(Boolean))].sort()
    const response = await fetch('/api/books/' + current.id + '/tags', {
      method: 'PUT', headers: {'Content-Type':'application/json'}, body: JSON.stringify(tags)
    })
    if (!response.ok) throw Error()
    current.tags = tags
    editing.value = false
  } catch { message.value = '标签保存失败，请重试' }
  finally { saving.value = false }
}
</script>
<template><template v-if="book"><nav><RouterLink :to="seriesPath(book)">← 系列</RouterLink><div class="actions">
<RouterLink v-if="siblings[index-1]" :to="'/book/'+siblings[index-1].id">上一卷</RouterLink>
<RouterLink v-if="siblings[index+1]" :to="'/book/'+siblings[index+1].id">下一卷</RouterLink></div></nav>
<div class="detail"><div><img class="cover" :src="coverURL(book)" alt="封面"><CoverPicker v-if="user?.admin" :key="book.id" :book="book"/></div><article><RouterLink :to="seriesPath(book)">{{book.series}}</RouterLink> · <RouterLink :to="'/library/'+book.libraryId">在 {{libraries.find(lib=>lib.id===book?.libraryId)?.name}} 中</RouterLink>
<h1>{{book.title}}</h1><p>第 {{book.number || index+1}} 卷 · {{book.pages}} 页</p><div class="actions"><RouterLink class="primary" :to="'/book/'+book.id+'/read'">阅读</RouterLink>
<RouterLink :to="'/book/'+book.id+'/read?incognito=true'">无痕阅读</RouterLink><a :href="'/api/books/'+book.id+'/file'" download>下载</a></div>
<BookMetadata :key="book.id" :book="book"/>
<section class="metadata"><h2>标签</h2>
<form v-if="editing" @submit.prevent="saveTags">
<label>每行一个标签<textarea rows="5" v-model="draft"></textarea></label>
<button :disabled="saving">保存</button> <button type="button" @click="editing=false">取消</button>
</form>
<template v-else><span v-for="tag in book.tags" :key="tag" class="chip">{{tag}}</span>
<button v-if="user?.admin" @click="editTags">编辑标签</button></template></section>
<dl><dt>文件大小</dt><dd>{{(book.bytes/1024).toFixed(1)}} KiB</dd><dt>文件格式</dt><dd>{{book.source.split('.').pop()?.toUpperCase()}}</dd><dt>文件来源</dt><dd>{{book.source}}</dd><dt>最后修改时间</dt><dd>{{new Date(book.modified).toLocaleString()}}</dd></dl></article></div></template><p v-else>书籍不存在</p></template>
