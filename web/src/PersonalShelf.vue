<script setup lang="ts">
import {computed, nextTick, ref, watch} from 'vue'
import {useRoute, useRouter} from 'vue-router'
import {Search} from '@lucide/vue'
import LoadingIndicator from './LoadingIndicator.vue'
import ViewportPager from './ViewportPager.vue'
import GridCapacity from './GridCapacity.vue'
import CatalogPagination from './CatalogPagination.vue'
import MixedSearch from './MixedSearch.vue'
import SeriesFavorite from './SeriesFavorite.vue'
import {favoriteURL, waitForSeries, type SeriesTarget} from './seriesFavorites'
import {collectionCount, folderCover, folderLibrary, type FolderRef} from './CollectionData'
import {appendShelfFilters, filterValues} from './shelfFilters'
import ReadBadge from './ReadBadge.vue'
import {isSaving, marks, setMark, waitForMarks, type MarkKind} from './bookMarks'
import {cardSeries, cardSubtitles, completedScan, coverURL, seriesPath, workRevision} from './library'
import {waitForLibraryWrites} from './bookEdits'
import {vNearbyCover} from './nearbyCover'
import {routePage, samePageSet} from './pagination'
import type {ShelfCard} from './shelfPages'
import {rememberKeyboardLink, restoreKeyboardLink, restoreShelfScroll} from './shelfScroll'
import {user} from './session'

const props = defineProps<{kind:MarkKind}>()
const route = useRoute(), router = useRouter()
const mark = computed(() => marks[props.kind])
const pageSize = ref(0)
const page = computed(() => routePage(route.query.page))
const query = computed(() => typeof route.query.q === 'string' ? route.query.q : '')
const search = ref(query.value)
const grid = ref<HTMLElement>()
type SeriesCard = SeriesTarget & {name:string; count:number; editions?:number; cover?:ShelfCard; coverFolder?:FolderRef}
const result = ref<{items:(ShelfCard|SeriesCard)[], total:number}>()
const loadedParams = ref('')
const nextPage = ref(0)
const loadingMore = ref(false)
const moreError = ref(false)
let moreController: AbortController | undefined
const favorite = computed(() => props.kind==='favorite')
const only = computed(() => favorite.value && (route.query.type==='book' || route.query.type==='series') ? route.query.type : '')
const tags = computed(() => ({tag:filterValues(route.query,'tag'),excludeTag:filterValues(route.query,'excludeTag')}))
const filtered = computed(() => query.value || only.value || tags.value.tag.length || tags.value.excludeTag.length)
function toggleType(type:'book'|'series') {
  const next = only.value ? undefined : type==='book' ? 'series' : 'book'
  router.replace({query:{...route.query,type:next,page:undefined}})
}
function seriesLink(item:SeriesCard) {
  if ('folder' in item) return seriesPath(item.folder)
  return {path:'/collections/'+encodeURIComponent(item.id),query:{...tags.value,type:only.value || undefined,
    from:'favorites',q:query.value || undefined,fromPage:route.query.page}}
}
const params = computed(() => {
  const p = new URLSearchParams({q:query.value,page:String(page.value),pageSize:String(pageSize.value)})
  if (favorite.value) {
    if (only.value) p.set('type',only.value)
    appendShelfFilters(p,tags.value)
  }
  return p.toString()
})
const removed = ref(new Set<string>())
function updateMark(key:string, enabled:boolean) {
  if (enabled) removed.value.delete(key)
  else removed.value.add(key)
}
const pages = computed(() => Math.ceil((result.value?.total ?? 0)/pageSize.value))
const subtitles = computed(() => cardSubtitles(result.value?.items.filter((i):i is ShelfCard=>'title' in i) ?? [],cardSeries))
const failed = ref(false), saveError = ref(''), revision = ref(0)
watch(search, (value,_,cleanup) => {
  if (favorite.value || value.trim() === query.value) return
  const timer = window.setTimeout(() => router.replace({query:{q:value.trim() || undefined}}),200)
  cleanup(() => clearTimeout(timer))
})
watch([() => props.kind, () => user.value?.id, query, page, params, completedScan, revision, () => favorite.value && only.value!=='book' && workRevision.value],
  async ([kind,account,q,at,filters], old, cleanup) => {
    if (!pageSize.value) return
    const changed = kind !== old[0] || account !== old[1] || filters !== old[4]
    if (changed) removed.value = new Set()
    // Keep the current page as an undo surface across background index refreshes.
    else if (removed.value.size && !failed.value) return
    const controller = new AbortController(), signal = controller.signal
    moreController?.abort()
    moreController = undefined
    loadingMore.value = false
    moreError.value = false
    cleanup(() => {
      controller.abort()
      moreController?.abort()
      moreController = undefined
      loadingMore.value = false
    })
    if (kind !== old[0] || q !== old[2]) search.value = q
    if (kind !== old[0] || account !== old[1] || !samePageSet(old[4], filters)) result.value = undefined
    failed.value = false
    saveError.value = ''
    try {
      await Promise.all([waitForMarks(kind),waitForLibraryWrites(),favorite.value && waitForSeries()])
      signal.throwIfAborted()
      if (!changed && removed.value.size) return
      const response = await fetch('/api/me/marks/'+kind+'?'+filters,{signal})
      if (!response.ok) throw Error()
      const data = await response.json()
      if (signal.aborted || (!changed && removed.value.size)) return
      const last = Math.max(1,Math.ceil(data.total/pageSize.value))
      if (at > last) {
        await router.replace({query:{...route.query,page:last>1 ? String(last) : undefined}})
        return
      }
      loadedParams.value = filters
      result.value = data
      nextPage.value = at + 1
    } catch {
      if (signal.aborted) return
      failed.value = true
    }
    await nextTick()
    if (!signal.aborted) {
      restoreShelfScroll(route.fullPath)
      restoreKeyboardLink(grid.value)
    }
  },{immediate:true})

async function loadMore() {
  const current = result.value
  const owner = user.value?.id
  const pageToLoad = nextPage.value
  if (!current || !owner || !pageToLoad || loadingMore.value || moreError.value || current.items.length >= current.total || loadedParams.value !== params.value) return
  const request = new URLSearchParams(params.value)
  request.set('page', String(pageToLoad))
  const controller = new AbortController()
  moreController = controller
  loadingMore.value = true
  try {
    await Promise.all([waitForMarks(props.kind),waitForLibraryWrites(),favorite.value && waitForSeries()])
    const response = await fetch('/api/me/marks/'+props.kind+'?'+request, {signal:controller.signal})
    if (!response.ok) throw Error()
    const data = await response.json() as {items:(ShelfCard|SeriesCard)[]; total:number}
    if (controller.signal.aborted || moreController !== controller || loadedParams.value !== params.value) return
    const seen = new Set(current.items.map(item => 'title' in item ? item.id : 'series:'+('folder' in item ? seriesPath(item.folder) : item.id)))
    const additions = data.items.filter(item => {
      const key = 'title' in item ? item.id : 'series:'+('folder' in item ? seriesPath(item.folder) : item.id)
      if (seen.has(key)) return false
      seen.add(key)
      return true
    })
    result.value = {items:[...current.items,...additions], total:data.total}
    nextPage.value = pageToLoad + 1
  } catch {
    if (!controller.signal.aborted && moreController === controller) moreError.value = true
  } finally {
    if (moreController === controller) {
      moreController = undefined
      loadingMore.value = false
    }
  }
}
function retryMore() {
  moreError.value = false
  void loadMore()
}

async function toggle(id:string) {
  const pageMarks = removed.value, enabled = pageMarks.has(id)
  const kind = props.kind
  saveError.value = ''
  try {
    await setMark(kind,id,enabled)
    if (removed.value === pageMarks) updateMark(id,enabled)
  } catch {
    if (removed.value === pageMarks) saveError.value = '无法'+(enabled ? mark.value.action : mark.value.remove)+'，请重试'
  }
}
</script>
<template>
  <div class="wrap" :class="{'shelf-ready':!!result && params === loadedParams && !failed}">
    <div class="row personal-heading catalog-toolbar">
      <div class="catalog-title">
        <div class="catalog-heading">
          <h1>{{mark.title}}</h1>
          <span v-if="result" class="shelf-count">{{result.total}} {{favorite?'项':'本'}}</span>
        </div>
        <CatalogPagination v-if="result" :page="page" :pages="pages" :label="mark.title+'分页'"/>
      </div>
      <div v-if="favorite" class="types" role="group" aria-label="收藏类型">
        <label><input type="checkbox" :checked="only!=='series'" :disabled="only==='book'" @change="toggleType('book')">卷册</label>
        <label><input type="checkbox" :checked="only!=='book'" :disabled="only==='series'" @change="toggleType('series')">系列</label>
      </div>
      <MixedSearch v-if="favorite" collections label="搜索我的收藏" placeholder="书名、系列或标签"/>
      <label v-else><Search :size="16" aria-hidden="true"/><input v-model="search" type="search" placeholder="搜索书名" :aria-label="'搜索'+mark.title"></label>
    </div>
    <GridCapacity v-model="pageSize" :page="page" :ready="!!result && params === loadedParams && !failed" :paused="!!removed.size"/>
    <p v-if="saveError" role="alert">{{saveError}}</p>
    <p v-if="failed" role="alert">无法加载{{mark.title}} <button @click="revision++">重试</button></p>
    <LoadingIndicator v-else-if="!result || params !== loadedParams" :label="'正在加载'+mark.title"/>
    <p v-else-if="!result.total" class="empty-state">{{filtered?(favorite?'没有匹配的收藏':'没有匹配的漫画'):favorite?'暂无收藏':'暂无稍后阅读的漫画'}}</p>
    <template v-else>
      <div ref="grid" class="grid">
        <div v-for="book in result.items" :key="'title' in book ? book.id : 'series:'+('folder' in book ? seriesPath(book.folder) : book.id)" class="marked-book">
          <template v-if="'name' in book">
            <RouterLink class="card" :to="seriesLink(book)" @click.capture="rememberKeyboardLink">
              <div class="card-cover">
                <img v-if="book.coverFolder || book.cover" v-nearby-cover="book.coverFolder ? folderCover(book.coverFolder)! : coverURL(book.cover!)" alt="">
                <span class="series-label">系列</span>
              </div>
              <strong class="card-title" :title="book.name">{{book.name}}</strong>
              <small class="truncate">{{'folder' in book ? folderLibrary(book.folder)+' · '+book.count+' 本' : book.coverFolder ? book.count+' 个系列' : collectionCount(book.count,book.editions)}}</small>
            </RouterLink>
            <SeriesFavorite :target="book" :saved-name="book.name" :removed="removed.has(favoriteURL(book))" @change="updateMark(favoriteURL(book),$event)"/>
          </template>
          <template v-else>
          <RouterLink class="card" :to="{path:'/book/'+book.id,query:{shelf:route.fullPath}}" @click.capture="rememberKeyboardLink">
            <div class="card-cover"><img v-nearby-cover="coverURL(book)" alt=""><ReadBadge v-if="book.completed"/></div>
            <strong class="card-title" :title="book.title">{{book.title}}</strong>
            <small><template v-if="subtitles.get(book)">{{subtitles.get(book)}} · </template>{{book.pages}} 页</small>
          </RouterLink>
          <button :class="kind" :disabled="isSaving(kind,book.id)" :aria-pressed="!removed.has(book.id)"
            :aria-label="(removed.has(book.id)?mark.action:mark.remove)+' '+book.title"
            :title="removed.has(book.id)?mark.action:mark.remove" @click="toggle(book.id)">
            <component :is="mark.icon" :size="17" :fill="removed.has(book.id)?'none':'currentColor'" aria-hidden="true"/>
          </button>
          </template>
        </div>
      </div>
      <ViewportPager :has-more="result.items.length < result.total" :loading="loadingMore" :generation="result.items.length" @load="loadMore"/>
      <LoadingIndicator v-if="loadingMore" inline label="正在加载更多"/>
      <p v-if="moreError" class="pager-error" role="alert">无法加载更多{{favorite?'收藏':'稍后阅读'}} <button @click="retryMore">重试</button></p>
    </template>
  </div>
</template>
<style scoped>
.personal-heading {flex-wrap:wrap;gap:10px}
.personal-heading:not(:has(.catalog-pagination)) {align-items:flex-end}
label {display:flex;align-items:center;position:relative;margin:0;max-width:100%;color:var(--text-muted)}
label svg {position:absolute;left:10px;pointer-events:none}
.types {display:flex;gap:14px;align-items:center}
.types label {gap:6px;cursor:pointer;color:inherit;font-size:14px}
.types input {margin:0;width:16px;height:16px;accent-color:var(--accent)}
@media(max-width:700px){.personal-heading:has(.catalog-pagination) .types {margin-bottom:8px}}
.series-label {position:absolute;bottom:8px;right:8px;padding:3px 7px;color:white;background:#10131ddd;font-size:12px;border-radius:5px}
input[type=search] {padding-left:32px;width:clamp(140px,22vw,260px);min-width:0}
.marked-book {position:relative;min-width:0;display:grid}
.marked-book button {position:absolute;top:12px;left:12px;width:34px;height:34px;padding:0;display:grid;place-items:center;color:var(--brand);background:#10131ddd;border:1px solid #ffffff26;border-radius:50%}
.marked-book button.favorite[aria-pressed=true] {color:#ff8999}
.marked-book button[aria-pressed=false] {color:white}
.marked-book button:hover {background:#292d37}
@media(max-width:420px){.catalog-heading {gap:6px}.catalog-heading h1 {font-size:22px}.types {gap:8px}}
</style>
