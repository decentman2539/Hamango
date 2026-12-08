<script setup lang="ts">
import SeriesCoverButton from "./SeriesCoverButton.vue"
import CoverPicker from './CoverPicker.vue'
import VolumePicker from './VolumePicker.vue'
import BookMetadata from './BookMetadata.vue'
import ReadStatus from './ReadStatus.vue'
import {user} from "./session"
import {ref,watch} from 'vue'
import BookLoadStatus from './BookLoadStatus.vue'
import {useBookDetail} from './bookDetail'
import {libraries,coverURL,seriesPath,message} from './library'
const {detail,book,error,refresh}=useBookDetail()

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
    const tags = new Set(draft.value.split('\n').map(tag => tag.trim()).filter(Boolean))
    const original = new Set(current.tags)
    const add = [...tags].filter(tag => !original.has(tag))
    const remove = [...original].filter(tag => !tags.has(tag))
    const response = await fetch('/api/books/' + current.id + '/tags', {
      method: 'PATCH', headers: {'Content-Type':'application/json'}, body: JSON.stringify({add, remove})
    })
    if (!response.ok) throw Error()
    if (book.value?.id === current.id) refresh()
  } catch { message.value = '标签保存失败，请重试' }
  finally { saving.value = false }
}
</script>
<template>
  <template v-if="book">
    <nav class="book-toolbar" aria-label="卷册导航">
      <RouterLink :to="seriesPath(book)">← 系列</RouterLink>
      <div class="actions">
        <RouterLink v-if="detail?.previous" :to="'/book/'+detail.previous">上一卷</RouterLink>
        <VolumePicker v-if="detail" :key="book.id" :book="book" :position="detail.position"/>
        <RouterLink v-if="detail?.next" :to="'/book/'+detail.next">下一卷</RouterLink>
      </div>
    </nav>
    <article class="book-detail">
      <div class="book-intro">
        <img class="book-cover" :src="coverURL(book)" alt="封面">
        <div class="book-heading">
          <RouterLink class="series-name" :to="seriesPath(book)">{{book.series}}</RouterLink>
          <RouterLink class="library-name" :to="'/library/'+book.libraryId">
            在 {{libraries.find(lib=>lib.id===book?.libraryId)?.name}} 中
          </RouterLink>
          <h1>{{book.title}}</h1>
          <p>第 {{book.number || detail?.position}} 卷 · {{book.pages}} 页</p>
        </div>
        <div class="book-reading">
          <div class="actions">
            <RouterLink class="primary" :to="'/book/'+book.id+'/read'">阅读</RouterLink>
            <RouterLink :to="'/book/'+book.id+'/read?incognito=true'">无痕阅读</RouterLink>
            <a v-if="user?.download" :href="'/api/books/'+book.id+'/file'" download>下载</a>
          </div>
          <ReadStatus :key="book.id" :id="book.id" :pages="book.pages"/>
          <p v-if="book.summary" class="summary">{{book.summary}}</p>
        </div>
      </div>
      <p v-if="book.writer">作者 · <RouterLink class="author-link" :to="{path:'/search', query:{q:book.writer}}">{{book.writer}}</RouterLink></p>
      <section v-if="book.tags.length || user?.admin" class="metadata">
        <h2>标签</h2>
        <form v-if="editing" @submit.prevent="saveTags">
          <label>每行一个标签<textarea rows="5" v-model="draft"></textarea></label>
          <button :disabled="saving">保存</button> <button type="button" @click="editing=false">取消</button>
        </form>
        <template v-else>
          <span v-for="tag in book.tags" :key="tag" class="chip">{{tag}}</span>
          <button v-if="user?.admin" @click="editTags">编辑标签</button>
        </template>
      </section>
      <dl>
        <dt>文件大小</dt><dd>{{(book.bytes/1024).toFixed(1)}} KiB</dd>
        <dt>文件格式</dt><dd>{{book.source.split('.').pop()?.toUpperCase()}}</dd>
        <dt>文件来源</dt><dd>{{book.source}}</dd>
        <dt>最后修改时间</dt><dd>{{new Date(book.modified).toLocaleString()}}</dd>
      </dl>
      <details v-if="user?.admin" :key="book.id">
        <summary>管理卷册</summary>
        <BookMetadata @saved="refresh" :book="book"/>
        <div class="actions cover-actions">
          <CoverPicker :book="book"/>
          <SeriesCoverButton :library="book.libraryId" :series="book.series" :book-id="book.id"/>
        </div>
      </details>
    </article>
  </template>
  <BookLoadStatus v-else :error="error" @retry="refresh"/>
</template>

<style scoped>
.book-toolbar { position: sticky; top: 64px; z-index: 1; }
.book-detail { padding: 24px; max-width: 1440px; margin: auto; overflow-wrap: anywhere; }
.book-intro { display: grid; grid-template-columns: minmax(0,212px) minmax(0,1fr); grid-template-rows: auto 1fr; gap: 12px 24px; align-items: start; }
.book-cover { grid-row: span 2; width: 100%; border-radius: 4px; }
.author-link { text-decoration: underline; text-underline-offset: .2em; }
.series-name { font-size: 24px; }
.library-name { margin-inline-start: 8px; color: #ccc; font-size: 14px; }
.book-heading h1 { font-size: 20px; font-weight: 500; }
.book-heading p { margin: 0; font-size: 14px; }
.book-reading { display: grid; gap: 12px; }
.summary { white-space: pre-line; margin: 0; }
.cover-actions { margin-top: 16px; }
summary { cursor: pointer; }
@media (max-width: 599px) {
  .book-toolbar { height: auto; min-height: 56px; padding: 6px 10px; gap: 8px; }
  .book-toolbar > a { flex-shrink: 0; }
  .book-toolbar .actions { justify-content: flex-end; gap: 8px; }
  .book-detail { padding: 16px; }
  .book-intro { grid-template-columns: minmax(0,1fr) minmax(0,2fr); gap: 16px; }
  .book-cover { grid-row: auto; }
  .book-reading { grid-column: 1 / -1; }
  .library-name { display: block; margin: 4px 0; }
}
</style>
