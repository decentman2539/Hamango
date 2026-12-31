<script setup lang="ts">
import {computed, ref, shallowRef, watch} from 'vue'
import {useRoute, useRouter, type LocationQueryRaw} from 'vue-router'
import {ArrowLeft, Folders, Layers, LibraryBig, Pencil, Plus, Sparkles} from '@lucide/vue'
import SeriesFavorite from './SeriesFavorite.vue'
import MixedSearch from './MixedSearch.vue'
import BookTags from './BookTags.vue'
import {filterValues, appendShelfFilters} from './shelfFilters'
import GridCapacity from './GridCapacity.vue'
import CatalogPagination from './CatalogPagination.vue'
import CollectionEditor from './CollectionEditor.vue'
import {collectionCount, folderCover, folderName, type CollectionDraft, type FolderCollection} from './CollectionData'
import LoadingIndicator from './LoadingIndicator.vue'
import ViewportPager from './ViewportPager.vue'
import ReadBadge from './ReadBadge.vue'
import {waitForLibraryWrites} from './bookEdits'
import {cardSeries, cardSubtitles, completedScan, workRevision, coverURL, message, seriesPath} from './library'
import {vNearbyCover} from './nearbyCover'
import {routePage, samePageSet} from './pagination'
import {user} from './session'
import type {ShelfCard} from './shelfPages'
import {rememberKeyboardLink, restoreKeyboardLink, restoreShelfScroll} from './shelfScroll'

interface Group { id:string; name:string; count:number; editions?:number; cover?:ShelfCard }
interface Detail { tags?:string[]; editions?:number; id:string; name:string; items:ShelfCard[]; total:number; revision?:number; books?:string[] }
type Result = {kind:'folders'; rows:FolderCollection[]} | {kind:'list'; items:Group[]; total:number} | {kind:'detail'; data:Detail}
interface Card { to:string | {path:string; query:LocationQueryRaw}; title:string; cover?:string; meta?:string; completed?:boolean }
interface View { tags?:string[]; editions?:number; name?:string; total:number; cards:Card[]; draft?:CollectionDraft }

const route = useRoute(), router = useRouter()
const tabs = [
  {key:'auto', label:'自动', icon:Sparkles},
  {key:'manual', label:'手动', icon:LibraryBig},
  {key:'folders', label:'目录', icon:Folders}
] as const
type Tab = typeof tabs[number]['key']
const id = computed(() => String(route.params.id || ''))
const tab = computed<Tab>(() => {
  if (id.value) return id.value.startsWith('m') ? 'manual' : id.value.startsWith('a') ? 'auto' : 'folders'
  return route.query.tab === 'manual' || route.query.tab === 'folders' ? route.query.tab : 'auto'
})
const allEditions = computed(() => tab.value === 'auto' && !!id.value && route.query.editions === 'all')
const pageSize = ref(0)
const page = computed(() => routePage(route.query.page))
const query = computed(() => typeof route.query.q === 'string' ? route.query.q : '')
const tags = computed(() => ({tag:filterValues(route.query,'tag'), excludeTag:filterValues(route.query,'excludeTag')}))
const filtered = computed(() => query.value || tags.value.tag.length || tags.value.excludeTag.length)
const draft = shallowRef<CollectionDraft>()
const grid = ref<HTMLElement>(), header = ref<HTMLElement>()
const result = shallowRef<Result>(), error = ref(''), retry = ref(0)
const loadedEndpoint = ref('')
const nextPage = ref(0)
const loadingMore = ref(false)
const moreError = ref(false)
let moreController: AbortController | undefined
function indexLink(kind:Tab, q = '', at = 1) {
  return {path:'/collections', query:{...tags.value, tab:kind === 'auto' ? undefined : kind, q:q || undefined, page:at > 1 ? String(at) : undefined}}
}
const fromFavorites = computed(() => route.query.from === 'favorites')
const back = computed(() => fromFavorites.value
  ? {path:'/favorites',query:{...tags.value,type:route.query.type,q:query.value || undefined,page:route.query.fromPage}}
  : indexLink(tab.value, query.value, routePage(route.query.fromPage)))
function returnToList(event:MouseEvent) {
  if (event.button || event.metaKey || event.altKey || event.ctrlKey || event.shiftKey) return
  if (history.state?.back === router.resolve(back.value).fullPath) {
    event.preventDefault()
    router.back()
  }
}
function detailLink(key:string | number) {
  return {path:'/collections/' + encodeURIComponent(key), query:{...tags.value, q:query.value || undefined, fromPage:page.value > 1 ? String(page.value) : undefined}}
}
watch([() => route.fullPath, user], () => { draft.value = undefined })

const endpoint = computed(() => {
  const params = new URLSearchParams()
  if (!id.value) {
    if (query.value) params.set('q',query.value)
    appendShelfFilters(params,tags.value)
  }
  if (tab.value === 'folders') {
    if (id.value) params.set('id',id.value)
    return '/api/collections' + (params.size ? '?' + params : '')
  }
  const root = tab.value === 'manual' ? '/api/manual-series' : '/api/work-series'
  params.set('page',String(page.value))
  params.set('pageSize',String(pageSize.value))
  if (allEditions.value) params.set('editions','all')
  return root + (id.value ? '/' + encodeURIComponent(id.value) : '') + '?' + params
})
watch([endpoint, user, retry, completedScan, () => tab.value === 'auto' && workRevision.value], async ([url, owner], previous, cleanup) => {
  const controller = new AbortController()
  const {signal} = controller
  cleanup(() => {
    controller.abort()
    moreController?.abort()
    moreController = undefined
    loadingMore.value = false
  })
  moreController?.abort()
  moreController = undefined
  loadingMore.value = false
  moreError.value = false
  if (previous[1] !== owner || previous[2] !== retry.value || !samePageSet(previous[0], url)) result.value = undefined
  error.value = ''
  if (!owner || (tab.value !== 'folders' && !pageSize.value)) return
  try {
    await waitForLibraryWrites()
    signal.throwIfAborted()
    const response = await fetch(url, {signal})
    if (signal.aborted) return
    if (!response.ok) {
      if (response.status === 404 || response.status === 400) {
        error.value = '找不到合集'
        return
      }
      throw Error()
    }
    const data = await response.json()
    if (signal.aborted) return
    loadedEndpoint.value = url
    if (tab.value === 'folders') {
      if (id.value && !data.length) error.value = '找不到合集'
      result.value = {kind:'folders', rows:data}
    } else if (id.value) result.value = {kind:'detail', data}
    else result.value = {kind:'list', items:data.items, total:data.total}
    nextPage.value = page.value + 1
  } catch {
    if (!signal.aborted) error.value = '无法读取合集'
  }
}, {immediate:true})

async function loadMore() {
  const current = result.value
  const pageToLoad = nextPage.value
  if (!current || current.kind === 'folders' || !pageToLoad || loadingMore.value || moreError.value || !view.value || view.value.cards.length >= view.value.total || loadedEndpoint.value !== endpoint.value) return
  const url = new URL(endpoint.value, window.location.origin)
  url.searchParams.set('page', String(pageToLoad))
  const controller = new AbortController()
  moreController = controller
  loadingMore.value = true
  try {
    await waitForLibraryWrites()
    const response = await fetch(url.pathname + url.search, {signal:controller.signal})
    if (!response.ok) throw Error()
    const data = await response.json()
    if (controller.signal.aborted || moreController !== controller || loadedEndpoint.value !== endpoint.value) return
    if (current.kind === 'list') {
      const seen = new Set(current.items.map(item => item.id))
      result.value = {kind:'list', total:data.total, items:[...current.items, ...data.items.filter((item:Group) => !seen.has(item.id))]}
    } else {
      const seen = new Set(current.data.items.map(item => item.id))
      result.value = {kind:'detail', data:{...current.data, total:data.total, items:[...current.data.items, ...data.items.filter((item:ShelfCard) => !seen.has(item.id))]}}
    }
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

// The directory endpoint supplies the complete visible set. Book groups are paged on the server.
const view = computed<View | undefined>(() => {
  const data = result.value
  if (!data || error.value) return
  if (data.kind === 'list') return {
    total:data.total,
    cards:data.items.map(row => ({
      to:detailLink(row.id),
      title:row.name,
      cover:row.cover?.id ? coverURL(row.cover) : undefined,
      meta:collectionCount(row.count, row.editions)
    }))
  }
  if (data.kind === 'detail') {
    const {id, name, total, items, revision, books} = data.data
    const subtitles = cardSubtitles(items, cardSeries)
    return {
      name, total, editions:data.data.editions, tags:data.data.tags, draft:tab.value === 'manual' && books ? {id, name, revision, books} : undefined,
      cards:items.map(book => ({
        to:{path:'/book/' + book.id, query:{shelf:route.fullPath}}, title:book.title, cover:coverURL(book), completed:book.completed,
        meta:[subtitles.get(book), book.pages + ' 页'].filter(Boolean).join(' · ')
      }))
    }
  }
  const start = (page.value - 1) * pageSize.value
  if (id.value) {
    const folder = data.rows[0]
    if (!folder) return
    return {
      name:folder.name, tags:folder.tags, total:folder.series.length, draft:folder,
      cards:folder.series.slice(start, start + pageSize.value).map(member => ({to:seriesPath(member), title:folderName(member), cover:folderCover(member)}))
    }
  }
  const rows = data.rows
  return {
    total:rows.length,
    cards:rows.slice(start, start + pageSize.value).map(row => ({
      to:detailLink(row.id), title:row.name, cover:folderCover(row.series[0]), meta:row.series.length + ' 个系列'
    }))
  }
})
const pages = computed(() => Math.max(1, Math.ceil((view.value?.total ?? 0) / pageSize.value)))
const ready = computed(() => !!view.value && loadedEndpoint.value === endpoint.value)
watch([view, error, () => route.fullPath], () => {
  if (!ready.value && !error.value) return
  if (view.value && page.value > pages.value) {
    router.replace({query:{...route.query, page:pages.value > 1 ? String(pages.value) : undefined}})
    return
  }
  restoreShelfScroll(route.fullPath)
  if (view.value) restoreKeyboardLink(grid.value)
}, {flush:'post'})
function create() {
  draft.value = tab.value === 'folders' ? {name:'', series:[]} : {name:'', books:[]}
}
function saved(key?:string | number) {
  const editing = !!draft.value?.id
  draft.value = undefined
  if (!key) router.replace(back.value)
  else if (editing) retry.value++
  else router.push('/collections/' + encodeURIComponent(key))
}
function conflict(reason:string) {
  draft.value = undefined
  message.value = reason
  retry.value++
}
function retryLoad() {
  header.value?.focus({preventScroll:true})
  retry.value++
}
</script>

<template>
  <div class="wrap" :class="{'shelf-ready':ready}">
    <div ref="header" class="collection-header catalog-toolbar" tabindex="-1">
      <div class="catalog-title">
        <RouterLink v-if="id" class="back" :to="back" :aria-label="fromFavorites?'返回我的收藏':'返回系列合集'" :title="fromFavorites?'返回我的收藏':'返回系列合集'" @click.capture="returnToList"><ArrowLeft :size="20" aria-hidden="true"/></RouterLink>
        <div v-if="!id" class="catalog-heading">
          <h1>系列合集</h1>
          <span v-if="view" class="shelf-count">{{ view.total }} 个合集</span>
        </div>
        <div v-else-if="view" class="catalog-heading">
          <h1 :title="view.name">{{ view.name }}</h1>
          <span class="shelf-count">{{ tab === 'folders' ? view.total + ' 个系列' : collectionCount(view.total, view.editions) }}</span>
        </div>
        <CatalogPagination v-if="view" :page="page" :pages="pages" label="合集分页"/>
      </div>
      <div class="collection-tools">
        <template v-if="!id">
          <div class="switcher" role="group" aria-label="合集类型">
            <RouterLink v-for="mode in tabs" :key="mode.key" :to="indexLink(mode.key,query)"
              :class="{active:tab === mode.key}" :aria-current="tab === mode.key ? 'page' : undefined">
              <component :is="mode.icon" :size="16" aria-hidden="true"/>{{ mode.label }}
            </RouterLink>
          </div>
          <MixedSearch collections :key="tab"/>
          <button v-if="user?.admin" class="primary create" @click="create"><Plus :size="17" aria-hidden="true"/>创建合集</button>
        </template>
        <div v-else-if="view" class="actions">
          <SeriesFavorite v-if="view.total" :target="{id}"/>
          <RouterLink v-if="view.editions && (view.editions > view.total || allEditions)"
            :to="{query:{...route.query, page:undefined, editions:allEditions ? undefined : 'all'}}">
            <Layers :size="16" aria-hidden="true"/>{{ allEditions ? '合并版本' : '全部版本' }}
          </RouterLink>
          <RouterLink v-if="tab === 'folders'" :to="{path:'/browse-series', query:{collection:id}}">在书架浏览</RouterLink>
          <button v-if="user?.admin && view.draft" @click="draft = view.draft"><Pencil :size="16" aria-hidden="true"/>编辑合集</button>
        </div>
      </div>
    </div>
    <BookTags v-if="view?.tags?.length" :tags="view.tags" path="/collections" :query="{tab:tab==='auto'?undefined:tab}"/>
    <GridCapacity v-model="pageSize" :page="page" :ready="ready" :paused="!!draft"/>
    <p v-if="error" role="alert">{{ error }} <button v-if="error !== '找不到合集'" @click="retryLoad">重试</button></p>
    <LoadingIndicator v-else-if="!view || !ready" label="正在加载合集"/>
    <template v-else>
      <p v-if="!view.total" class="empty-state">{{ id ? (tab === 'folders' ? '暂无系列' : '暂无卷册') : filtered ? '没有匹配的合集' : '暂无合集' }}</p>
      <div v-else ref="grid" class="grid" :class="{directory:tab === 'folders'}">
        <div v-for="card in view.cards" :key="typeof card.to === 'string' ? card.to : card.to.path" class="card-entry">
        <RouterLink class="card" :to="card.to" @click.capture="rememberKeyboardLink">
          <div class="card-cover">
            <img v-if="card.cover" v-nearby-cover="card.cover" alt="">
            <span v-else class="no-cover"><Folders :size="34" aria-hidden="true"/></span>
            <ReadBadge v-if="card.completed"/>
          </div>
          <strong class="card-title" :title="card.title">{{ card.title }}</strong>
          <small v-if="card.meta" class="truncate" :title="card.meta"><Layers v-if="!id" :size="14" aria-hidden="true"/> {{ card.meta }}</small>
        </RouterLink>
        </div>
      </div>
      <ViewportPager v-if="tab !== 'folders' && view.cards.length < view.total" :has-more="view.cards.length < view.total" :loading="loadingMore" :generation="view.cards.length" @load="loadMore"/>
      <LoadingIndicator v-if="loadingMore" inline label="正在加载更多"/>
      <p v-if="moreError" class="pager-error" role="alert">无法加载更多合集 <button @click="retryMore">重试</button></p>
    </template>
    <CollectionEditor v-if="draft && user?.admin" :draft="draft" @dismiss="draft = undefined" @saved="saved" @conflict="conflict"/>
  </div>
</template>

<style scoped>
.card-entry {display:contents}
.collection-header, .switcher, .switcher a, .back {display:flex; align-items:center; gap:10px}
.collection-header {flex-wrap:wrap; outline:none}
.collection-tools {display:contents}
.catalog-title:has(.back) {flex:1 1 min(330px, 100%)}
.back {flex:none}
.back + .catalog-heading {flex:1;flex-wrap:nowrap}
.actions {margin-left:auto; gap:8px}
.switcher {padding:3px; gap:0; background:var(--bg-input); border:1px solid var(--border-subtle); border-radius:var(--radius-md)}
.switcher a {height:32px; padding:0 10px; gap:6px; border-radius:5px; color:var(--text-secondary); font-size:14px}
.switcher a:hover, .back:hover {color:var(--accent-hover)}
.switcher .active {color:var(--accent-hover); background:var(--accent-soft)}
.back {width:36px; height:36px; justify-content:center; background:var(--bg-surface); border-radius:var(--radius-sm)}
.no-cover {display:grid; place-items:center; aspect-ratio:2/3; background:var(--bg-input); color:var(--text-muted); border-radius:var(--radius-sm)}
small svg {vertical-align:top; margin-right:1px}
@media (max-width:740px) {
  .catalog-title {flex:1 1 auto}
  .catalog-title:has(.catalog-pagination) .catalog-heading {flex-wrap:wrap}
  .create {order:1; margin-left:auto; padding-inline:10px}
  .switcher {order:2}
  .switcher a {padding-inline:9px}
  .switcher svg {display:none}
  .collection-search {order:3; max-width:none; flex-basis:220px}
  .collection-header {gap:8px}
  .actions {margin-left:0}
  h1 {font-size:22px}
}
@media (max-width:700px) {
  .collection-header:has(.catalog-pagination) .collection-tools {display:flex;gap:8px;align-items:center;flex-wrap:wrap}
}
@media (max-width:420px) {
  .catalog-heading {gap:5px}
  .shelf-count {font-size:12px}
  .switcher a {padding-inline:7px}
}
</style>
