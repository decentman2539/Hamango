<script setup lang="ts">
import {localMinute} from './activityTime'
import {vImagePlaceholder, vNearbyCover} from './nearbyCover'
import {libraryPath, workRevision, creatorFields, cardSeries, isStandalone, coverURL, seriesPath, formatBytes} from './library'
import {ArrowLeft, BookOpen, BookPlus, ChevronLeft, ChevronRight, Download, EyeOff, Pencil, Play, X} from '@lucide/vue'
import BookTagEditor from './BookTagEditor.vue'
import type {ShelfCard} from './shelfPages'
import ReadBadge from './ReadBadge.vue'
import {restoreShelfScroll, useShelfReturn} from './shelfScroll'
import SeriesCoverButton from "./SeriesCoverButton.vue"
import CoverPicker from './CoverPicker.vue'
import RemoveBooks from './RemoveBooks.vue'
import BookMetadata from './BookMetadata.vue'
import {useRoute, useRouter} from 'vue-router'
import {computed, defineAsyncComponent, nextTick, onMounted, onUnmounted, ref, watch} from 'vue'
import {useDownloadPermission, user} from "./session"
import BookTags from './BookTags.vue'
import BookPreviews from './BookPreviews.vue'
import BookLoadStatus from './BookLoadStatus.vue'
import {useBookDetail} from './bookDetail'
import {marks, markKinds, isSaving, setMark, type MarkKind} from './bookMarks'

const {detail, book, body, previewURL, isEpub, error, refresh} = useBookDetail(true)
const route = useRoute()
const router = useRouter()
const returnShelf = useShelfReturn()
const volumeQuery = computed(() => ({
  shelf: returnShelf.value,
  list: returnShelf.value ? route.query.list : undefined,
}))
const backTarget = computed(() => {
  if (returnShelf.value) return returnShelf.value
  if (book.value) return isStandalone(book.value) ? libraryPath(book.value.libraryId) : seriesPath(book.value)
  return '/library'
})
function afterRemoval() {
  const target = router.resolve(backTarget.value)
  const current = detail.value
  if (current && !current.previous && !current.next && target.params.series===current.book.series &&
      target.params.library===current.book.libraryId) {
    return router.replace(libraryPath(current.book.libraryId))
  }
  return router.replace(backTarget.value)
}
const readTarget = computed(() => ({
  path: '/book/' + book.value?.id + '/read',
  query: {list: route.query.list, shelf: returnShelf.value},
}))
function readPage(page:number) {
  void router.push({...readTarget.value, state:{previewPage:body.value.physical(page)}})
}

useDownloadPermission()
const dates = computed(() => {
  const b = book.value
  if (!b) return []
  const entries = [
    {label:'入库', value:b.added},
    {label:'书籍更新', value:b.updated},
    {label:'资料更新', value:b.metadataUpdated},
    {label:'文件修改', value:b.modified},
  ]
  return entries.flatMap(({label, value}) => {
    if (!value) return []
    const date = new Date(value)
    if (!Number.isFinite(date.getTime())) return []
    return [{label, iso:date.toISOString(), text:localMinute(date)}]
  })
})
const showManage = ref(false)
const metadataEditor = ref<InstanceType<typeof BookMetadata>>()
const tagEditor = ref<InstanceType<typeof BookTagEditor>>()
function afterEdit() {
  refresh()
  if (!metadataEditor.value?.editing && !tagEditor.value?.dirty) showManage.value = false
}
const progress = computed(() => detail.value?.recordedPage ?? 0)
const inProgress = computed(() => !!book.value && progress.value > 0 && progress.value < body.value.physical(body.value.count))
type Recommendation = ShelfCard & {collectionId?:string}
const recommendations = ref<Recommendation[]>([])
const seriesLink = computed(() => recommendations.value.find(item=>item.collectionId)?.collectionId)
const ReadListDialog = defineAsyncComponent(()=>import('./ReadListDialog.vue'))
const choosingList = ref(false)
const joined = ref('')
const markError = ref('')
async function toggleMark(kind:MarkKind) {
  const current = detail.value
  if (!current) return
  const id = current.book.id, enabled = !current[kind]
  markError.value = ''
  try {
    await setMark(kind,id,enabled)
    if (detail.value?.book.id === id) detail.value[kind] = enabled
  } catch {
    if (detail.value?.book.id === id) markError.value = '无法更新' + marks[kind].title + '，请重试'
  }
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && showManage.value) showManage.value = false
}
onMounted(() => {
  document.addEventListener('keydown', onKeydown)
})
onUnmounted(() => document.removeEventListener('keydown', onKeydown))

watch(error, failure => {
  if (failure && !book.value) restoreShelfScroll(route.fullPath)
}, {flush:'post'})
watch([book, workRevision], ([current], [previous], cleanup) => {
  if (current?.id !== previous?.id) {
    showManage.value = false
    choosingList.value = false
    joined.value = ''
    recommendations.value = []
    markError.value = ''
  }
  if (!current || !user.value) return
  // Let the detail request finish before competing for connections with the reader chunk.
  if (!(navigator as Navigator & {connection?: {saveData?: boolean}}).connection?.saveData) {
    void import('./Reader.vue').catch(() => {}) // Router retries on actual navigation.
  }
  const controller = new AbortController()
  const {signal} = controller
  cleanup(() => controller.abort())
  fetch('/api/books/'+encodeURIComponent(current.id)+'/recommendations', {signal}).then(async response => {
    if (!response.ok) return
    const items: Recommendation[] = await response.json()
    if (!signal.aborted) recommendations.value = items
  }).catch(() => {}).finally(async () => {
    await nextTick()
    if (!signal.aborted) restoreShelfScroll(route.fullPath)
  })
}, {immediate:true})
</script>

<template>
  <div class="detail-root">
  <template v-if="book">
    <BookLoadStatus v-if="error" :error="error" @retry="refresh"/>
    <article class="book-page">
      <section class="book-hero">
        <div class="book-hero-backdrop" aria-hidden="true">
          <img :src="coverURL(book)" alt="" class="backdrop-img">
          <div class="backdrop-scrim"></div>
        </div>

        <div class="hero-toolbar">
          <div class="hero-toolbar-left">
            <RouterLink :to="backTarget" class="hero-icon-btn" aria-label="返回" title="返回">
              <ArrowLeft :size="18" aria-hidden="true"/>
            </RouterLink>
            <button v-if="user?.admin" type="button" class="hero-icon-btn" :class="{active: showManage}" aria-label="编辑元数据与封面" title="编辑元数据与封面" @click="showManage = true">
              <Pencil :size="18" aria-hidden="true"/>
            </button>
            <RemoveBooks :key="book.id" label="删除漫画" icon-only :books="[book]" @removed="afterRemoval"/>
            <RouterLink v-if="cardSeries(book)" class="series-name" :to="seriesPath(book)">{{book.series}}</RouterLink>
            <template v-else-if="book.writer">
              <RouterLink v-for="name in [...new Set(book.writer.split(',').map(v=>v.trim()).filter(Boolean))]" :key="name"
                class="series-name" :to="{path:libraryPath(book.libraryId),query:{writer:name}}">{{name}}</RouterLink>
            </template>
          </div>
          <div v-if="detail?.previous || detail?.next" class="hero-toolbar-right">
            <RouterLink v-if="detail?.previous" class="hero-icon-btn" aria-label="上一卷" title="上一卷" :to="{path:'/book/'+detail.previous, query:volumeQuery}"><ChevronLeft :size="18"/></RouterLink>
            <RouterLink v-if="detail?.next" class="hero-icon-btn" aria-label="下一卷" title="下一卷" :to="{path:'/book/'+detail.next, query:volumeQuery}"><ChevronRight :size="18"/></RouterLink>
          </div>
        </div>

        <div class="book-hero-grid">
          <RouterLink :to="readTarget" class="book-cover-frame" :title="inProgress ? '点击继续阅读' : '点击开始阅读'">
            <img v-image-placeholder class="book-cover" fetchpriority="high" :src="coverURL(book)" :alt="book.title">
            <ReadBadge v-if="progress>=body.physical(body.count)"/>
            <span class="cover-read-overlay" aria-hidden="true">
              <Play :size="18" aria-hidden="true"/>
            </span>
          </RouterLink>

          <div class="book-meta-col">
            <div class="title-block">
              <h1 id="volume-title" class="book-title">{{book.title}}</h1>
              <div class="book-submeta">
                <template v-if="!isStandalone(book)">
                  <span>第 {{book.number || detail?.position}} 卷</span>
                  <span class="meta-dot">·</span>
                </template>
                <span>{{body.count}} 页</span>
                <span class="meta-dot">·</span>
                <span>{{formatBytes(book.bytes)}}</span>
              </div>
              <div class="book-dates">
                <RouterLink v-if="book.releaseDate" class="release-date" :aria-label="'按发行年份浏览 ' + book.releaseDate.slice(0, 4)"
                  :to="{path:libraryPath(book.libraryId)+'/volumes', query:{releaseYear:book.releaseDate.slice(0, 4)}}">
                  <span>发行</span><time :datetime="book.releaseDate">{{book.releaseDate}}</time>
                </RouterLink>
                <span v-for="date in dates" :key="date.label">
                  <span>{{date.label}}</span><time :datetime="date.iso">{{date.text}}</time>
                </span>
              </div>
            </div>

            <div class="book-actions">
              <RouterLink class="primary action-btn" :to="readTarget">
                <BookOpen :size="18" aria-hidden="true"/>
                {{inProgress ? '继续阅读' : '阅读'}}
              </RouterLink>
              <RouterLink class="secondary-btn action-btn" :to="{path:readTarget.path, query:{...readTarget.query, incognito:'true'}}">
                <EyeOff :size="18" aria-hidden="true"/>
                无痕阅读
              </RouterLink>
              <button v-for="kind in markKinds" :key="kind" class="secondary-btn action-btn mark-btn"
                :class="kind" :aria-pressed="!!detail?.[kind]" :disabled="isSaving(kind,book.id)"
                :aria-label="detail?.[kind] ? marks[kind].remove : marks[kind].action"
                :title="detail?.[kind] ? marks[kind].remove : marks[kind].action" @click="toggleMark(kind)">
                <component :is="marks[kind].icon" :size="17" :fill="detail?.[kind] ? 'currentColor' : 'none'" aria-hidden="true"/>
                <span>{{detail?.[kind] ? marks[kind].active : marks[kind].action}}</span>
              </button>
              <button class="secondary-btn action-btn mark-btn" aria-label="加入书单" title="加入书单" @click="choosingList=true">
                <BookPlus :size="17" aria-hidden="true"/><span>加入书单</span>
              </button>
              <ReadListDialog v-if="choosingList" :key="book.id" :books="[book.id]" @joined="text=>{choosingList=false;joined=text}" @dismiss="choosingList=false"/>
              <a v-if="user?.download" class="secondary-btn action-btn" :href="'/api/books/'+book.id+'/file'" download>
                <Download :size="18" aria-hidden="true"/>
                下载
              </a>
            </div>

            <p v-if="joined" role="status">{{joined}}</p>
            <p v-if="markError" role="alert">{{markError}}</p>
            <p v-if="book.summary" class="book-summary">{{book.summary}}</p>

            <div v-if="(book.writer && cardSeries(book)) || creatorFields.some(f => book?.[f.key])" class="compact-creators">
              <span v-if="book.writer && cardSeries(book)" class="creator-group">
                <span class="meta-k">作者</span>
                <RouterLink v-for="name in [...new Set(book.writer.split(',').map(v => v.trim()).filter(Boolean))]" :key="name" class="creator-link" :to="{path:libraryPath(book.libraryId), query:{writer:name}}">{{name}}</RouterLink>
              </span>
              <template v-for="field in creatorFields" :key="field.key">
                <span v-if="book[field.key]" class="creator-group">
                  <span class="meta-k">{{field.label}}</span>
                  <RouterLink v-for="name in [...new Set(book[field.key]?.split(',').map(v => v.trim()).filter(Boolean))]" :key="name" class="creator-link" :to="{path:libraryPath(book.libraryId), query:{creator:(field.key === 'coverArtist' ? 'cover' : field.key)+':'+name, filters:'open'}}">{{name}}</RouterLink>
                </span>
              </template>
            </div>

            <BookTags :tags="book.tags" :path="libraryPath(book.libraryId)" :aliases="detail?.tagAliases"/>
          </div>
        </div>
      </section>

      <BookPreviews v-if="book.pages > 0 && !isEpub" :key="previewURL(1)+body.key" :webtoon="detail?.webtoon"
        class="book-body" :count="body.count" :url="page=>previewURL(body.physical(page))" @select="readPage"/>

      <section v-if="recommendations.length" class="book-body recommendations-section">
        <h2>推荐漫画
          <RouterLink v-if="seriesLink" class="series-link" :to="'/collections/'+seriesLink">查看合集<ChevronRight :size="16" aria-hidden="true"/></RouterLink>
        </h2>
        <div class="grid">
          <RouterLink
            v-for="rec in recommendations"
            :key="rec.id"
            class="card"
            :to="{path: '/book/' + rec.id, query: {shelf: returnShelf}}"
          >
            <div class="card-cover"><img v-nearby-cover="coverURL(rec)" alt="" fetchpriority="low"><ReadBadge v-if="rec.completed"/></div>
            <strong class="card-title" :title="rec.title">{{rec.title}}</strong>
            <small><span v-if="rec.collectionId" class="related">同系列 · </span><template v-else-if="cardSeries(rec)">{{rec.series}} · </template>{{rec.pages}} 页</small>
          </RouterLink>
        </div>
      </section>
    </article>

    <Teleport to="body">
      <Transition name="modal-fade">
        <div v-if="user?.admin && showManage" class="modal-backdrop" role="dialog" aria-modal="true" aria-label="编辑卷册" @click.self="showManage = false">
          <div class="modal-dialog" :key="book.id">
            <div class="modal-header">
              <h2>编辑卷册</h2>
              <button type="button" class="modal-close" aria-label="关闭" title="关闭" @click="showManage = false"><X :size="18"/></button>
            </div>
            <div class="modal-body">
              <BookMetadata ref="metadataEditor" :book="book" @saved="afterEdit"/>
              <BookTagEditor ref="tagEditor" :book="book" @saved="afterEdit"/>
              <div class="actions cover-actions">
                <CoverPicker :book="book" :order="body" :version="detail?.fileVersion"/>
                <SeriesCoverButton v-if="!isStandalone(book)" :library="book.libraryId" :series="book.series" :book-id="book.id"/>
              </div>
            </div>
          </div>
        </div>
      </Transition>
    </Teleport>
  </template>
  <BookLoadStatus v-else :error="error" @retry="refresh"/>
  </div>
</template>

<style scoped>
.book-page {
  container-type: inline-size;
  --gutter: clamp(16px, 3vw, 36px);
  overflow-wrap: anywhere;
}

.book-hero {
  position: relative;
  overflow: hidden;
  padding: 14px var(--gutter) 20px;
}

.book-hero-backdrop {
  position: absolute;
  inset: 0;
  z-index: 0;
  pointer-events: none;
  overflow: hidden;
}

.backdrop-img {
  object-fit: cover;
  object-position: center 32%;
  filter: blur(12px) saturate(1.28);
  position: absolute;
  inset: -28px;
  width: calc(100% + 56px);
  height: calc(100% + 56px);
  max-width: none;
}

.backdrop-scrim {
  position: absolute;
  inset: 0;
  background: linear-gradient(
    to bottom,
    var(--cover-start) 0%,
    var(--cover-middle) 55%,
    var(--bg-canvas) 100%
  );
}

.hero-toolbar {
  position: relative;
  z-index: 1;
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 14px;
}

.hero-toolbar-left,
.hero-toolbar-right {
  display: flex;
  align-items: center;
  gap: 8px;
}

.hero-toolbar-left :deep(.remove-books),
.hero-icon-btn {
  display: inline-grid;
  place-items: center;
  width: 34px;
  height: 34px;
  padding: 0;
  border-radius: 999px;
  background:var(--border-subtle);
  border: 1px solid rgba(255, 255, 255, 0.12);
  color: var(--text-primary);
  backdrop-filter: blur(10px);
  transition: background-color 0.18s var(--ease-out), border-color 0.18s var(--ease-out);
}
.hero-toolbar-left :deep(.remove-books:not(.armed)) {color:var(--error)}
.hero-toolbar-left :deep(.remove-books.armed) {width:auto;border-radius:var(--radius-sm);padding-inline:8px}
.hero-icon-btn:hover,
.hero-icon-btn.active {
  background: rgba(255, 255, 255, 0.18);
  border-color: rgba(255, 255, 255, 0.25);
  color:var(--text-primary);
}

.book-hero-grid {
  position: relative;
  z-index: 1;
  min-width: 0;
  display: grid;
  grid-template-columns: 204px minmax(0, 1fr);
  gap: 24px;
  align-items: start;
}

.book-cover-frame {
  position: relative;
  display: block;
  border-radius: 10px;
  overflow: hidden;
  box-shadow: 0 20px 48px rgba(0, 0, 0, 0.65), 0 0 0 1px rgba(255, 255, 255, 0.12);
  background: var(--bg-surface);
  cursor: pointer;
}

.book-cover {
  display: block;
  width: 100%;
  aspect-ratio: 2 / 3;
  object-fit: cover;
  transition: transform 0.28s var(--ease-out), filter 0.28s var(--ease-out);
}

.cover-read-overlay {
  position: absolute;
  inset: 0;
  display: grid;
  place-items: center;
  background: rgba(0, 0, 0, 0.32);
  color:white;
  opacity: 0;
  transition: opacity 0.22s var(--ease-out);
}

.book-cover-frame:hover .book-cover {
  transform: scale(1.03);
  filter: brightness(0.85);
}
.book-cover-frame:hover .cover-read-overlay {
  opacity: 1;
}

.book-meta-col {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.hero-toolbar-left {min-width:0;flex-wrap:wrap}
.hero-toolbar-right, .hero-icon-btn {flex:none}
.hero-toolbar {gap:12px}
.series-name {
  margin-left:4px;
  font-size:15px;
  font-weight:600;
  color:var(--text-primary);
}
.series-name:hover {
  text-decoration: underline;
}

.title-block {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.book-title {
  margin: 0;
  font-size: clamp(19px, 2cqi, 22px);
  font-weight: 700;
  line-height: 1.35;
  letter-spacing: 0;
  color:var(--text-primary);
  text-shadow: 0 2px 12px rgba(0, 0, 0, 0.35);
}

.book-submeta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 7px;
  font-size: 13px;
  color:var(--text-secondary);
}

.meta-dot {
  opacity: 0.4;
}

.book-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 9px;
}

.action-btn {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  padding: 7px 14px;
  border-radius: 8px;
  font-size: 13.5px;
  font-weight: 600;
}

.secondary-btn {
  background:var(--border-subtle);
  border: 1px solid rgba(255, 255, 255, 0.14);
  color: var(--text-primary);
  backdrop-filter: blur(8px);
  transition: background-color 0.18s var(--ease-out), border-color 0.18s var(--ease-out), transform 0.12s var(--ease-out);
}
.secondary-btn:hover {
  background: rgba(255, 255, 255, 0.17);
  border-color: rgba(255, 255, 255, 0.26);
  color:var(--text-primary);
}
.secondary-btn:active {
  transform: scale(0.97);
}

.book-summary {
  margin: 0;
  max-width: 70ch;
  font-size: 13.5px;
  line-height: 1.6;
  color:var(--text-secondary);
  white-space: pre-line;
}

.compact-creators {
  display: flex;
  flex-wrap: wrap;
  gap: 8px 16px;
  font-size: 12.5px;
}

.creator-group {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.creator-link {
  color: var(--text-primary);
  text-decoration: underline;
  text-underline-offset: 2px;
}
.creator-link:hover {
  color: var(--accent-hover);
}

.book-dates {
  display:flex;
  flex-wrap:wrap;
  gap:3px 14px;
  font-size:12px;
  font-variant-numeric:tabular-nums;
  color:var(--text-secondary);
}
.book-dates > * {display:inline-flex;align-items:baseline;gap:6px;white-space:nowrap}
.book-dates span > span, .book-dates a > span {color:var(--text-muted)}
.release-date time {color:var(--accent-hover)}
.release-date:hover time {text-decoration:underline}

.meta-k {
  color: var(--text-muted);
  margin-right: 4px;
}

.book-body {
  min-width: 0;
  padding: 16px var(--gutter) 20px;
  border-top: 1px solid var(--border-subtle);
}

.recommendations-section {
  padding-bottom: 36px;
}
.recommendations-section .grid {margin-top:12px}
.series-link {display:inline-flex;align-items:center;margin-left:auto;font-size:13px}
.related, .series-link, .mark-btn[aria-pressed="true"] {color:var(--accent)}
.favorite[aria-pressed="true"] {color:var(--favorite)}
.mark-btn span {min-width:4em}
.favorite span {min-width:3em}
@container (max-width: 720px) {
  .mark-btn span {display:none}
  .book-actions .mark-btn {padding-inline:8px}
}

.book-body :deep(h2) {
  margin: 0;
  font-size: 17px;
  font-weight: 600;
  display: flex;
  align-items: center;
  gap: 9px;
}

.book-body :deep(h2)::before {
  content: "";
  display: inline-block;
  width: 4px;
  height: 16px;
  border-radius: 999px;
  background: var(--accent);
}

/* Modal Dialog */
.modal-backdrop {
  position: fixed;
  inset: 0;
  z-index: 90;
  background: rgba(0, 0, 0, 0.65);
  backdrop-filter: blur(6px);
  display: grid;
  place-items: center;
  padding: 20px;
}

.modal-dialog {
  width: min(640px, 100%);
  max-height: 85dvh;
  display: flex;
  flex-direction: column;
  background: var(--bg-surface);
  border: 1px solid var(--border-strong);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-lg);
  overflow: hidden;
}

.modal-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 16px 20px;
  border-bottom: 1px solid var(--border-subtle);
}

.modal-header h2 {
  margin: 0;
  font-size: 17px;
}

.modal-close {
  width: 30px;
  height: 30px;
  padding: 0;
  border: 0;
  border-radius: 999px;
  background: transparent;
  color: var(--text-secondary);
  font-size: 20px;
  line-height: 1;
}
.modal-close:hover {
  background: var(--bg-hover);
  color: var(--text-primary);
}

.modal-body {
  padding: 20px;
  overflow-y: auto;
}

.cover-actions {
  margin-top: 16px;
  padding-top: 16px;
  border-top: 1px solid var(--border-subtle);
}

.modal-fade-enter-active,
.modal-fade-leave-active {
  transition: opacity 0.18s var(--ease-out);
}
.modal-fade-enter-from,
.modal-fade-leave-to {
  opacity: 0;
}

@container (max-width: 930px) {
  .book-hero-grid {grid-template-columns:156px minmax(0,1fr);gap:14px 20px}
  .book-meta-col {display:contents}
  .book-cover-frame {grid-row:1 / 3}
  .title-block, .book-actions {grid-column:2}
  .book-summary, .compact-creators, .inline-tags {grid-column:1 / -1}
  .book-actions {align-self:start}
}
@container (max-width: 720px) {
  .book-actions {gap:6px}
  .book-actions .action-btn {padding:8px 10px;gap:5px}
  .book-hero-grid {grid-template-columns:132px minmax(0,1fr);gap:12px 16px}
}
@container (max-width: 600px) {
  .book-hero-grid {grid-template-columns:96px minmax(0,1fr);gap:12px}
  .title-block {display:contents}
  .book-title {grid-column:2;font-size:17px}
  .book-submeta {grid-column:2;gap:4px;font-size:12px;align-self:end}
  .book-dates, .book-actions {grid-column:1 / -1}
  .book-dates {gap:4px 12px}
  .hero-toolbar {margin-bottom:12px}
}
</style>
