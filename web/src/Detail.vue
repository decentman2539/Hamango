<script setup lang="ts">
import SeriesCoverButton from "./SeriesCoverButton.vue"
import CoverPicker from './CoverPicker.vue'
import BookMetadata from './BookMetadata.vue'
import ReadStatus from './ReadStatus.vue'
import {user} from "./session"
import {ref,watch} from 'vue'
import {useBookDetail} from './bookDetail'
import {libraries,coverURL,seriesPath,message} from './library'
const {detail,book,status,refresh}=useBookDetail()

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
<RouterLink v-if="detail?.previous" :to="'/book/'+detail.previous">上一卷</RouterLink>
<RouterLink v-if="detail?.next" :to="'/book/'+detail.next">下一卷</RouterLink></div></nav>
<div class="detail"><div><img class="cover" :src="coverURL(book)" alt="封面"><CoverPicker v-if="user?.admin" :key="book.id" :book="book"/><SeriesCoverButton v-if="user?.admin" :key="book.id+'-series'" :library="book.libraryId" :series="book.series" :book-id="book.id"/></div><article><RouterLink :to="seriesPath(book)">{{book.series}}</RouterLink> · <RouterLink :to="'/library/'+book.libraryId">在 {{libraries.find(lib=>lib.id===book?.libraryId)?.name}} 中</RouterLink>
<h1>{{book.title}}</h1><p>第 {{book.number || detail?.position}} 卷 · {{book.pages}} 页</p><div class="actions"><RouterLink class="primary" :to="'/book/'+book.id+'/read'">阅读</RouterLink>
<RouterLink :to="'/book/'+book.id+'/read?incognito=true'">无痕阅读</RouterLink><a v-if="user?.download" :href="'/api/books/'+book.id+'/file'" download>下载</a></div>
<ReadStatus :key="book.id" :id="book.id" :pages="book.pages"/>
<BookMetadata @saved="refresh" :key="book.id" :book="book"/>
<section class="metadata"><h2>标签</h2>
<form v-if="editing" @submit.prevent="saveTags">
<label>每行一个标签<textarea rows="5" v-model="draft"></textarea></label>
<button :disabled="saving">保存</button> <button type="button" @click="editing=false">取消</button>
</form>
<template v-else><span v-for="tag in book.tags" :key="tag" class="chip">{{tag}}</span>
<button v-if="user?.admin" @click="editTags">编辑标签</button></template></section>
<dl><dt>文件大小</dt><dd>{{(book.bytes/1024).toFixed(1)}} KiB</dd><dt>文件格式</dt><dd>{{book.source.split('.').pop()?.toUpperCase()}}</dd><dt>文件来源</dt><dd>{{book.source}}</dd><dt>最后修改时间</dt><dd>{{new Date(book.modified).toLocaleString()}}</dd></dl></article></div></template><p v-else>{{status}} <button v-if="status!=='正在加载卷册…'" @click="refresh">重试</button></p></template>
