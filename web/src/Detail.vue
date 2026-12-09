<script setup lang="ts">
import {creatorFields} from './library'
import {useShelfReturn} from './shelfScroll'
import SeriesCoverButton from "./SeriesCoverButton.vue"
import CoverPicker from './CoverPicker.vue'
import VolumePicker from './VolumePicker.vue'
import BookMetadata from './BookMetadata.vue'
import ReadStatus from './ReadStatus.vue'
import {useRoute, useRouter} from 'vue-router'
import {computed, ref, watch} from 'vue'
import {useDownloadPermission, user} from "./session"
import BookTags from './BookTags.vue'
import BookLoadStatus from './BookLoadStatus.vue'
import {useBookDetail} from './bookDetail'
import {libraries,coverURL,seriesPath} from './library'
const {detail,book,error,refresh}=useBookDetail()
const route = useRoute(), router = useRouter()
const returnShelf = useShelfReturn()
const volumeQuery = computed(() => ({
  shelf: returnShelf.value,
  list: returnShelf.value ? route.query.list : undefined,
}))
const duplicates = computed(() => {
  const target = route.query.duplicates
  if (typeof target !== 'string' || !target.startsWith('/manage/duplicates')) return undefined
  const resolved = router.resolve(target)
  return resolved.path === '/manage/duplicates' ? {path: resolved.path, query: resolved.query} : undefined
})
useDownloadPermission()
const titleElement = ref<HTMLHeadingElement>()
const expandedTitle = ref(false)
const titleOverflows = ref(false)
watch([titleElement, () => book.value?.title], ([element], _, cleanup) => {
  if (!element) return
  const measure = () => {
    const lineHeight = parseFloat(getComputedStyle(element).lineHeight)
    titleOverflows.value = element.scrollHeight > 3 * lineHeight + 1
  }
  const observer = new ResizeObserver(measure)
  observer.observe(element)
  measure()
  cleanup(() => observer.disconnect())
}, {flush:'post'})
watch(() => book.value?.title, () => { expandedTitle.value = false })

</script>
<template>
  <template v-if="book">
    <BookLoadStatus v-if="error" :error="error" @retry="refresh"/>
    <nav class="book-toolbar" aria-label="卷册导航">
      <RouterLink v-if="duplicates" :to="duplicates">← 重复卷册</RouterLink>
      <RouterLink v-if="returnShelf" :to="returnShelf"><span aria-hidden="true">← </span>{{returnShelf.startsWith('/search?') ? '返回搜索' : '返回书架'}}</RouterLink>
      <RouterLink v-else :to="seriesPath(book)">← 系列</RouterLink>
      <div class="actions">
        <RouterLink v-if="detail?.previous" :to="{path:'/book/'+detail.previous, query:volumeQuery}">上一卷</RouterLink>
        <VolumePicker v-if="detail" :key="book.id" :book="book" :position="detail.position" :query="volumeQuery"/>
        <RouterLink v-if="detail?.next" :to="{path:'/book/'+detail.next, query:volumeQuery}">下一卷</RouterLink>
      </div>
    </nav>
    <article class="book-detail">
      <div class="book-intro">
        <img class="book-cover" :src="coverURL(book)" alt="封面">
        <div class="book-heading">
          <RouterLink class="series-name" :to="seriesPath(book)">{{book.series}}</RouterLink>
          <RouterLink class="library-name" :to="'/library/'+book.libraryId">
            {{ libraries.find(lib => lib.id === book?.libraryId)?.name || '所属书库' }}
          </RouterLink>
          <h1 ref="titleElement" id="volume-title" :class="{'long-title':!expandedTitle}">{{book.title}}</h1>
          <button v-if="titleOverflows" class="title-toggle" aria-controls="volume-title"
            :aria-expanded="expandedTitle" @click="expandedTitle = !expandedTitle">{{expandedTitle ? '收起书名' : '展开书名'}}</button>
          <p>第 {{book.number || detail?.position}} 卷 · {{book.pages}} 页</p>
        </div>
        <div class="book-reading">
          <ReadStatus :key="book.id + ':' + book.pages" :id="book.id" :pages="book.pages" v-slot="{inProgress}">
            <div class="actions">
              <RouterLink class="primary" :to="{path:'/book/'+book.id+'/read', query:{list:route.query.list, shelf:route.query.shelf}}">{{inProgress ? '继续阅读' : '阅读'}}</RouterLink>
              <RouterLink :to="{path:'/book/'+book.id+'/read', query:{list:route.query.list, shelf:route.query.shelf, incognito:'true'}}">无痕阅读</RouterLink>
              <a v-if="user?.download" :href="'/api/books/'+book.id+'/file'" download>下载</a>
            </div>
          </ReadStatus>
          <p v-if="book.summary" class="summary">{{book.summary}}</p>
        </div>
      </div>
      <p v-if="book.releaseDate">发行日期 ·
        <RouterLink class="metadata-link"
          :to="{path:'/library/'+book.libraryId, query:{releaseYear:book.releaseDate.slice(0, 4)}}"
          :aria-label="'按发行年份浏览 '+book.releaseDate.slice(0, 4)">
          <time :datetime="book.releaseDate">{{book.releaseDate}}</time>
        </RouterLink>
      </p>
      <p v-if="book.writer">作者 · <RouterLink v-for="name in [...new Set(book.writer.split(',').map(value => value.trim()).filter(Boolean))]" :key="name" class="metadata-link" :to="{path:'/library/'+book.libraryId, query:{writer:name}}">{{name}} </RouterLink></p>
      <template v-for="field in creatorFields" :key="field.key">
        <p v-if="book[field.key]">{{field.label}} · <RouterLink v-for="name in [...new Set(book[field.key]?.split(',').map(value => value.trim()).filter(Boolean))]" :key="name" class="metadata-link" :to="{path:'/library/'+book.libraryId, query:{creator:(field.key === 'coverArtist' ? 'cover' : field.key)+':'+name, filters:'open'}}">{{name}} </RouterLink></p>
      </template>
      <BookTags :key="book.id" :book="book" @saved="refresh"/>

      <dl>
        <dt>文件大小</dt><dd>{{(book.bytes/1024).toFixed(1)}} KiB</dd>
        <dt>文件格式</dt><dd><RouterLink v-if="detail?.format" class="chip" :to="{path:'/library/'+book.libraryId, query:{format:detail.format}}"
          :aria-label="'按格式浏览 '+book.source.split('.').pop()?.toUpperCase()">{{book.source.split('.').pop()?.toUpperCase()}}</RouterLink>
          <template v-else>{{book.source.split('.').pop()?.toUpperCase()}}</template></dd>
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
.book-cover { grid-row: span 2; width: 100%; max-height: min(48dvh, 340px); object-fit: contain; border-radius: 4px; }
.metadata-link { text-decoration: underline; text-underline-offset: .2em; }
.series-name { font-size: 24px; }
.library-name { margin-inline-start: 8px; color: #ccc; font-size: 14px; }
.book-heading h1 { font-size: 20px; line-height: 1.4; font-weight: 500; }
.book-heading p { margin: 0; font-size: 14px; }
.book-reading { display: grid; gap: 12px; }
.summary { white-space: pre-line; margin: 0; }
.cover-actions { margin-top: 16px; }
summary { cursor: pointer; }
.title-toggle { display:none; }
@media (max-width: 599px) {
  .long-title { display:-webkit-box; -webkit-line-clamp:3; -webkit-box-orient:vertical; overflow:hidden; }
  .title-toggle { display:inline-block; color:#ffc15c; background:transparent; padding:4px 0; }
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
