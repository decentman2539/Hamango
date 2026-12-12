<script setup lang="ts">
import {creatorFields, type Book} from './library'
import {useShelfReturn} from './shelfScroll'
import SeriesCoverButton from "./SeriesCoverButton.vue"
import CoverPicker from './CoverPicker.vue'
import BookMetadata from './BookMetadata.vue'
import {useRoute, useRouter} from 'vue-router'
import {computed, onMounted, onUnmounted, ref, watch} from 'vue'
import {useDownloadPermission, user} from "./session"
import BookTags from './BookTags.vue'
import BookLoadStatus from './BookLoadStatus.vue'
import {useBookDetail} from './bookDetail'
import {coverURL, seriesPath} from './library'

const {detail, book, error, refresh} = useBookDetail()
const route = useRoute()
const router = useRouter()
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
const backTarget = computed(() => {
  if (duplicates.value) return duplicates.value
  if (returnShelf.value) return returnShelf.value
  if (book.value) return seriesPath(book.value)
  return '/library'
})
const readTarget = computed(() => ({
  path: '/book/' + book.value?.id + '/read',
  query: {list: route.query.list, shelf: route.query.shelf},
}))

useDownloadPermission()
const titleElement = ref<HTMLHeadingElement>()
const expandedTitle = ref(false)
const titleOverflows = ref(false)
const showManage = ref(false)
const inProgress = ref(false)

async function loadProgress(b: Book) {
  try {
    const res = await fetch('/api/progress/' + encodeURIComponent(b.id))
    if (res.ok) {
      const p = await res.json()
      inProgress.value = Boolean(p && p.page > 0 && !p.completed)
    } else {
      inProgress.value = false
    }
  } catch {
    inProgress.value = false
  }
}

// Recommended manga (reserved backend endpoint `/api/books/:id/recommendations`
// for future author/tag-based recommendations, with graceful fallback to same library)
const recommendations = ref<Book[]>([])

async function loadRecommendations(current: Book) {
  try {
    const recRes = await fetch(`/api/books/${encodeURIComponent(current.id)}/recommendations?limit=8`)
    if (recRes.ok) {
      const data = await recRes.json()
      const items: Book[] = Array.isArray(data) ? data : (data.items || [])
      recommendations.value = items.filter(b => b.id !== current.id).slice(0, 8)
      return
    }
    const shelfRes = await fetch(`/api/shelf?library=${current.libraryId}&limit=12`)
    if (shelfRes.ok) {
      const data = await shelfRes.json()
      const items: Book[] = data.items || []
      recommendations.value = items.filter(b => b.id !== current.id).slice(0, 8)
    } else {
      recommendations.value = []
    }
  } catch {
    recommendations.value = []
  }
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && showManage.value) showManage.value = false
}
onMounted(() => document.addEventListener('keydown', onKeydown))
onUnmounted(() => document.removeEventListener('keydown', onKeydown))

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
}, {flush: 'post'})

watch(() => book.value?.id, () => {
  expandedTitle.value = false
  showManage.value = false
  if (book.value) {
    void loadProgress(book.value)
    void loadRecommendations(book.value)
  }
}, {immediate: true})
</script>

<template>
  <div class="detail-root">
  <template v-if="book">
    <BookLoadStatus v-if="error" :error="error" @retry="refresh"/>
    <article class="book-page">
      <!-- Ambient blurred cover hero section -->
      <section class="book-hero">
        <div class="book-hero-backdrop" aria-hidden="true">
          <img :src="coverURL(book)" alt="" class="backdrop-img">
          <div class="backdrop-scrim"></div>
        </div>

        <!-- Minimal Komga-style icon toolbar -->
        <div class="hero-toolbar">
          <div class="hero-toolbar-left">
            <RouterLink :to="backTarget" class="hero-icon-btn" aria-label="返回" title="返回">
              <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m12 19-7-7 7-7"/><path d="M19 12H5"/></svg>
            </RouterLink>
            <button v-if="user?.admin" type="button" class="hero-icon-btn" :class="{active: showManage}" aria-label="编辑元数据与封面" title="编辑元数据与封面" @click="showManage = true">
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M17 3a2.85 2.83 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5Z"/></svg>
            </button>
          </div>
          <div v-if="detail?.previous || detail?.next" class="hero-toolbar-right">
            <RouterLink v-if="detail?.previous" class="hero-nav-pill" :to="{path:'/book/'+detail.previous, query:volumeQuery}">← 上一卷</RouterLink>
            <RouterLink v-if="detail?.next" class="hero-nav-pill" :to="{path:'/book/'+detail.next, query:volumeQuery}">下一卷 →</RouterLink>
          </div>
        </div>

        <!-- Main hero content: Clickable Cover + Tightly Structured Right Column -->
        <div class="book-hero-grid">
          <RouterLink :to="readTarget" class="book-cover-frame" :title="inProgress ? '点击继续阅读' : '点击开始阅读'">
            <img class="book-cover" :src="coverURL(book)" :alt="book.title">
            <span class="cover-read-overlay" aria-hidden="true">
              <svg width="26" height="26" viewBox="0 0 24 24" fill="currentColor"><polygon points="6 4 20 12 6 20 6 4"/></svg>
            </span>
          </RouterLink>

          <div class="book-meta-col">
            <!-- Hierarchy 1: Clean series link -->
            <div class="book-eyebrow">
              <RouterLink class="series-name" :to="seriesPath(book)">{{book.series}}</RouterLink>
            </div>

            <!-- Hierarchy 2: Main Title + Compact Submeta -->
            <div class="title-block">
              <h1 ref="titleElement" id="volume-title" class="book-title" :class="{'long-title': !expandedTitle}">{{book.title}}</h1>
              <button v-if="titleOverflows" class="title-toggle" aria-controls="volume-title"
                :aria-expanded="expandedTitle" @click="expandedTitle = !expandedTitle">{{expandedTitle ? '收起书名' : '展开书名'}}</button>
              <div class="book-submeta">
                <span>第 {{book.number || detail?.position}} 卷</span>
                <span class="meta-dot">·</span>
                <span>{{book.pages}} 页</span>
                <span class="meta-dot">·</span>
                <RouterLink v-if="detail?.format" class="format-pill" :to="{path:'/library/'+book.libraryId, query:{format:detail.format}}">
                  {{book.source.split('.').pop()?.toUpperCase()}}
                </RouterLink>
                <span v-else class="format-pill">{{book.source.split('.').pop()?.toUpperCase()}}</span>
                <span class="meta-dot">·</span>
                <span>{{(book.bytes / 1024).toFixed(1)}} KiB</span>
                <template v-if="book.releaseDate">
                  <span class="meta-dot">·</span>
                  <RouterLink class="meta-inline-link" :to="{path:'/library/'+book.libraryId, query:{releaseYear:book.releaseDate.slice(0, 4)}}">
                    <time :datetime="book.releaseDate">{{book.releaseDate}}</time>
                  </RouterLink>
                </template>
              </div>
            </div>

            <!-- Hierarchy 3: Primary Actions -->
            <div class="book-actions">
              <RouterLink class="primary action-btn" :to="readTarget">
                <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2 3h6a4 4 0 0 1 4 4v14a3 3 0 0 0-3-3H2z"/><path d="M22 3h-6a4 4 0 0 0-4 4v14a3 3 0 0 1 3-3h7z"/></svg>
                {{inProgress ? '继续阅读' : '阅读'}}
              </RouterLink>
              <RouterLink class="secondary-btn action-btn" :to="{path:'/book/'+book.id+'/read', query:{list:route.query.list, shelf:route.query.shelf, incognito:'true'}}">
                <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94"/><path d="M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19"/><line x1="1" y1="1" x2="23" y2="23"/></svg>
                无痕阅读
              </RouterLink>
              <a v-if="user?.download" class="secondary-btn action-btn" :href="'/api/books/'+book.id+'/file'" download>
                <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/></svg>
                下载
              </a>
            </div>

            <!-- Hierarchy 4: Summary & Creators (when present) -->
            <p v-if="book.summary" class="book-summary">{{book.summary}}</p>

            <div v-if="book.writer || creatorFields.some(f => book?.[f.key])" class="compact-creators">
              <span v-if="book.writer" class="creator-group">
                <span class="meta-k">作者</span>
                <RouterLink v-for="name in [...new Set(book.writer.split(',').map(v => v.trim()).filter(Boolean))]" :key="name" class="creator-link" :to="{path:'/library/'+book.libraryId, query:{writer:name}}">{{name}}</RouterLink>
              </span>
              <template v-for="field in creatorFields" :key="field.key">
                <span v-if="book[field.key]" class="creator-group">
                  <span class="meta-k">{{field.label}}</span>
                  <RouterLink v-for="name in [...new Set(book[field.key]?.split(',').map(v => v.trim()).filter(Boolean))]" :key="name" class="creator-link" :to="{path:'/library/'+book.libraryId, query:{creator:(field.key === 'coverArtist' ? 'cover' : field.key)+':'+name, filters:'open'}}">{{name}}</RouterLink>
                </span>
              </template>
            </div>

            <!-- Hierarchy 5: Compact Inline Tags + Compact File Details -->
            <div class="meta-footer">
              <BookTags :key="book.id" :book="book" @saved="refresh"/>
              <div class="compact-file-meta">
                <span><span class="meta-k">来源</span> <span class="mono-path">{{book.source}}</span></span>
                <span><span class="meta-k">更新</span> {{new Date(book.modified).toLocaleString()}}</span>
              </div>
            </div>
          </div>
        </div>
      </section>

      <!-- Recommended Manga Section -->
      <section v-if="recommendations.length" class="book-body recommendations-section">
        <div class="section-header">
          <h2>推荐漫画</h2>
        </div>
        <div class="grid">
          <RouterLink
            v-for="rec in recommendations"
            :key="rec.id"
            class="card"
            :to="{path: '/book/' + rec.id, query: {shelf: returnShelf}}"
          >
            <img :src="coverURL(rec)" :alt="rec.title" loading="lazy">
            <strong class="card-title" :title="rec.title">{{rec.title}}</strong>
            <small>{{rec.series}} · {{rec.pages}} 页</small>
          </RouterLink>
        </div>
      </section>
    </article>

    <!-- Admin Metadata & Cover Editor Modal Dialog -->
    <Teleport to="body">
      <Transition name="modal-fade">
        <div v-if="user?.admin && showManage" class="modal-backdrop" role="dialog" aria-modal="true" aria-label="编辑卷册" @click.self="showManage = false">
          <div class="modal-dialog" :key="book.id">
            <div class="modal-header">
              <h2>编辑卷册</h2>
              <button type="button" class="modal-close" aria-label="关闭" @click="showManage = false">×</button>
            </div>
            <div class="modal-body">
              <BookMetadata @saved="refresh(); showManage = false" :book="book"/>
              <div class="actions cover-actions">
                <CoverPicker :book="book"/>
                <SeriesCoverButton :library="book.libraryId" :series="book.series" :book-id="book.id"/>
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
  overflow-wrap: anywhere;
}

.book-hero {
  position: relative;
  overflow: hidden;
  padding: 16px 36px 32px;
}

.book-hero-backdrop {
  position: absolute;
  inset: 0;
  z-index: 0;
  pointer-events: none;
  overflow: hidden;
}

.backdrop-img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  filter: blur(52px) saturate(1.45) brightness(0.42);
  transform: scale(1.2);
  opacity: 0.78;
}

.backdrop-scrim {
  position: absolute;
  inset: 0;
  background: linear-gradient(
    to bottom,
    rgba(15, 17, 23, 0.32) 0%,
    rgba(15, 17, 23, 0.72) 68%,
    var(--bg-canvas) 100%
  );
}

.hero-toolbar {
  position: relative;
  z-index: 1;
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 18px;
}

.hero-toolbar-left,
.hero-toolbar-right {
  display: flex;
  align-items: center;
  gap: 8px;
}

.hero-icon-btn {
  display: inline-grid;
  place-items: center;
  width: 34px;
  height: 34px;
  padding: 0;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.08);
  border: 1px solid rgba(255, 255, 255, 0.12);
  color: var(--text-primary);
  backdrop-filter: blur(10px);
  transition: background-color 0.18s var(--ease-out), border-color 0.18s var(--ease-out);
}
.hero-icon-btn:hover,
.hero-icon-btn.active {
  background: rgba(255, 255, 255, 0.18);
  border-color: rgba(255, 255, 255, 0.25);
  color: #ffffff;
}

.hero-nav-pill {
  padding: 5px 12px;
  border-radius: 999px;
  font-size: 12.5px;
  font-weight: 500;
  background: rgba(255, 255, 255, 0.08);
  border: 1px solid rgba(255, 255, 255, 0.12);
  color: var(--text-primary);
  backdrop-filter: blur(10px);
}
.hero-nav-pill:hover {
  background: rgba(255, 255, 255, 0.16);
}

.book-hero-grid {
  position: relative;
  z-index: 1;
  min-width: 0;
  display: grid;
  grid-template-columns: 204px minmax(0, 1fr);
  gap: 28px;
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
  color: #ffffff;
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
  gap: 14px;
  padding-top: 2px;
}

.book-eyebrow {
  display: flex;
  align-items: center;
  font-size: 13.5px;
}

.series-name {
  font-weight: 600;
  color: var(--accent-hover);
}
.series-name:hover {
  text-decoration: underline;
}

.title-block {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.book-title {
  margin: 0;
  font-size: 28px;
  font-weight: 700;
  line-height: 1.25;
  letter-spacing: 0;
  color: #ffffff;
  text-shadow: 0 2px 12px rgba(0, 0, 0, 0.35);
}

.book-submeta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 7px;
  font-size: 13px;
  color: rgba(255, 255, 255, 0.72);
}

.meta-dot {
  opacity: 0.4;
}

.format-pill {
  padding: 1px 7px;
  border-radius: 4px;
  background: rgba(255, 255, 255, 0.1);
  border: 1px solid rgba(255, 255, 255, 0.12);
  font-size: 11px;
  font-weight: 600;
  letter-spacing: 0.04em;
  color: var(--text-primary);
}
.format-pill:hover {
  border-color: var(--accent);
  color: var(--accent-hover);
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
  padding: 8px 16px;
  border-radius: 8px;
  font-size: 13.5px;
  font-weight: 600;
}

.secondary-btn {
  background: rgba(255, 255, 255, 0.09);
  border: 1px solid rgba(255, 255, 255, 0.14);
  color: var(--text-primary);
  backdrop-filter: blur(8px);
  transition: background-color 0.18s var(--ease-out), border-color 0.18s var(--ease-out), transform 0.12s var(--ease-out);
}
.secondary-btn:hover {
  background: rgba(255, 255, 255, 0.17);
  border-color: rgba(255, 255, 255, 0.26);
  color: #ffffff;
}
.secondary-btn:active {
  transform: scale(0.97);
}

.book-summary {
  margin: 0;
  max-width: 70ch;
  font-size: 13.5px;
  line-height: 1.6;
  color: rgba(255, 255, 255, 0.8);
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

.meta-footer {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding-top: 10px;
  border-top: 1px solid rgba(255, 255, 255, 0.08);
}

.compact-file-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 20px;
  font-size: 12px;
  color: var(--text-muted);
}

.meta-k {
  color: var(--text-muted);
  margin-right: 4px;
}

.mono-path {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 11.5px;
  color: var(--text-secondary);
}

.book-body {
  min-width: 0;
  padding: 8px 36px 40px;
}

.recommendations-section {
  padding-top: 20px;
  border-top: 1px solid var(--border-subtle);
}

.section-header h2 {
  margin: 0 0 4px;
  font-size: 17px;
  font-weight: 600;
  display: flex;
  align-items: center;
  gap: 9px;
}

.section-header h2::before {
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

.title-toggle {
  display: none;
}

@media (max-width: 720px) {
  h1 {font-size:22px; overflow-wrap:anywhere}
  .book-hero {
    padding: 14px 16px 24px;
  }
  .book-hero-grid {
    grid-template-columns: 120px minmax(0, 1fr);
    gap: 16px;
  }
  .book-body {
    padding: 8px 16px 36px;
  }
  .long-title {
    display: -webkit-box;
    -webkit-line-clamp: 3;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }
  .title-toggle {
    display: inline-block;
    align-self: flex-start;
    color: var(--accent-hover);
    background: transparent;
    border: 0;
    padding: 2px 0;
    font-size: 12.5px;
  }
}
</style>
