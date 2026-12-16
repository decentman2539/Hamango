<script setup lang="ts">
import {computed, ref, shallowRef, watch} from 'vue'
import {useRoute, useRouter, type LocationQueryRaw} from 'vue-router'
import {ArrowLeft, Folders, Layers, LibraryBig, Pencil, Plus, Sparkles} from '@lucide/vue'
import ShelfMode from './ShelfMode.vue'
import SeriesFavorite from './SeriesFavorite.vue'
import {seriesFavorites, waitForSeries, type SeriesTarget} from './seriesFavorites'
import MixedSearch from './MixedSearch.vue'
import BookTags from './BookTags.vue'
import {filterValues, appendShelfFilters} from './shelfFilters'
import CatalogPagination from './CatalogPagination.vue'
import CollectionEditor from './CollectionEditor.vue'
import {collectionPageSize as pageSize, collectionCount, folderCover, folderName, folderLibrary, type CollectionDraft, type FolderCollection, type FolderRef} from './CollectionData'
import LoadingIndicator from './LoadingIndicator.vue'
import ReadBadge from './ReadBadge.vue'
import {waitForLibraryWrites} from './bookEdits'
import {cardSeries, cardSubtitles, completedScan, workRevision, coverURL, message, seriesPath} from './library'
import {vNearbyCover} from './nearbyCover'
import {routePage} from './pagination'
import {user} from './session'
import type {ShelfCard} from './shelfPages'
import {rememberKeyboardLink, restoreKeyboardLink, restoreShelfScroll} from './shelfScroll'

const props = defineProps<{favorites?:boolean}>()
interface Group { id:string; folder?:FolderRef; coverFolder?:FolderRef; name:string; count:number; editions?:number; cover?:ShelfCard }
interface Detail { tags?:string[]; aliases?:string[]; editions?:number; id:string; name:string; items:ShelfCard[]; total:number; revision?:number; books?:string[] }
type Result = {kind:'folders'; rows:FolderCollection[]} | {kind:'list'; items:Group[]; total:number} | {kind:'detail'; data:Detail}
interface Card { target?:SeriesTarget; to:string | {path:string; query:LocationQueryRaw}; title:string; cover?:string; meta?:string; completed?:boolean }
interface View { tags?:string[]; aliases?:string[]; editions?:number; name?:string; total:number; cards:Card[]; draft?:CollectionDraft }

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
const page = computed(() => routePage(route.query.page))
const query = computed(() => typeof route.query.q === 'string' ? route.query.q : '')
const tags = computed(() => ({tag:filterValues(route.query,'tag'), excludeTag:filterValues(route.query,'excludeTag')}))
const filtered = computed(() => query.value || tags.value.tag.length || tags.value.excludeTag.length)
const draft = shallowRef<CollectionDraft>()
const grid = ref<HTMLElement>(), header = ref<HTMLElement>()
const result = shallowRef<Result>(), error = ref(''), retry = ref(0)
function indexLink(kind:Tab, q = '', at = 1) {
  return {path:'/collections', query:{...tags.value, tab:kind === 'auto' ? undefined : kind, q:q || undefined, page:at > 1 ? String(at) : undefined}}
}
const fromFavorites = computed(() => route.query.from === 'favorites')
const back = computed(() => fromFavorites.value
  ? {path:'/favorites/series',query:{...tags.value,q:query.value || undefined,page:route.query.fromPage}}
  : indexLink(tab.value, query.value, routePage(route.query.fromPage)))
function returnToList(event:MouseEvent) {
  if (event.button || event.metaKey || event.altKey || event.ctrlKey || event.shiftKey) return
  if (history.state?.back === router.resolve(back.value).fullPath) {
    event.preventDefault()
    router.back()
  }
}
function detailLink(key:string | number) {
  return {path:'/collections/' + encodeURIComponent(key), query:{...tags.value, from:props.favorites ? 'favorites' : undefined, q:query.value || undefined, fromPage:page.value > 1 ? String(page.value) : undefined}}
}
watch([() => route.fullPath, user], () => { draft.value = undefined })

const endpoint = computed(() => {
  const params = new URLSearchParams()
  if (!id.value) {
    if (query.value) params.set('q',query.value)
    appendShelfFilters(params,tags.value)
  }
  if (props.favorites) {
    params.set('page',String(page.value))
    return seriesFavorites + '?' + params
  }
  if (tab.value === 'folders') {
    if (id.value) params.set('id',id.value)
    return '/api/collections' + (params.size ? '?' + params : '')
  }
  const root = tab.value === 'manual' ? '/api/manual-series' : '/api/work-series'
  params.set('page',String(page.value))
  if (allEditions.value) params.set('editions','all')
  return root + (id.value ? '/' + encodeURIComponent(id.value) : '') + '?' + params
})
watch([endpoint, user, retry, completedScan, () => tab.value === 'auto' && workRevision.value], async ([url, owner], previous, cleanup) => {
  const controller = new AbortController()
  const {signal} = controller
  cleanup(() => controller.abort())
  if (previous[0] !== url || previous[1] !== owner || previous[2] !== retry.value) result.value = undefined
  error.value = ''
  if (!owner) return
  try {
    await Promise.all([waitForLibraryWrites(), props.favorites && waitForSeries()])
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
    if (tab.value === 'folders') {
      if (id.value && !data.length) error.value = '找不到合集'
      result.value = {kind:'folders', rows:data}
    } else if (id.value) result.value = {kind:'detail', data}
    else result.value = {kind:'list', items:data.items, total:data.total}
  } catch {
    if (!signal.aborted) error.value = '无法读取合集'
  }
}, {immediate:true})

// The directory endpoint supplies the complete visible set. Book groups are paged on the server.
const view = computed<View | undefined>(() => {
  const data = result.value
  if (!data || error.value) return
  if (data.kind === 'list') return {
    total:data.total,
    cards:data.items.map(row => ({
      to:row.folder ? seriesPath(row.folder) : detailLink(row.id),
      target:props.favorites ? (row.folder ? {folder:row.folder} : {id:row.id}) : undefined,
      title:row.name,
      cover:row.coverFolder ? folderCover(row.coverFolder) : row.cover?.id ? coverURL(row.cover) : undefined,
      meta:row.folder ? folderLibrary(row.folder) + ' · ' + row.count + ' 本' :
        row.coverFolder ? row.count + ' 个系列' : collectionCount(row.count, row.editions)
    }))
  }
  if (data.kind === 'detail') {
    const {id, name, total, items, revision, books} = data.data
    const subtitles = cardSubtitles(items, cardSeries)
    return {
      name, total, editions:data.data.editions, tags:data.data.tags, aliases:data.data.aliases, draft:tab.value === 'manual' && books ? {id, name, revision, books} : undefined,
      cards:items.map(book => ({
        to:{path:'/book/' + book.id, query:{shelf:route.fullPath}}, title:book.title, cover:coverURL(book), completed:book.completed,
        meta:[subtitles.get(book), book.pages + ' 页'].filter(Boolean).join(' · ')
      }))
    }
  }
  const start = (page.value - 1) * pageSize
  if (id.value) {
    const folder = data.rows[0]
    if (!folder) return
    return {
      name:folder.name, tags:folder.tags, total:folder.series.length, draft:folder,
      cards:folder.series.slice(start, start + pageSize).map(member => ({to:seriesPath(member), title:folderName(member), cover:folderCover(member)}))
    }
  }
  const rows = data.rows
  return {
    total:rows.length,
    cards:rows.slice(start, start + pageSize).map(row => ({
      to:detailLink(row.id), title:row.name, cover:folderCover(row.series[0]), meta:row.series.length + ' 个系列'
    }))
  }
})
const pages = computed(() => Math.max(1, Math.ceil((view.value?.total ?? 0) / pageSize)))
watch([view, error, () => route.fullPath], () => {
  if (!view.value && !error.value) return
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
  <div class="wrap" :class="{'shelf-ready':!!view}">
    <div ref="header" class="collection-header" tabindex="-1">
      <template v-if="favorites">
        <div class="heading"><h1>我的收藏</h1><span v-if="view" class="shelf-count">{{view.total}} 个系列</span></div>
        <ShelfMode to="/favorites"/>
        <MixedSearch collections/>
      </template>
      <template v-else-if="!id">
        <div class="heading">
          <h1>系列合集</h1>
          <span v-if="view" class="shelf-count">{{ view.total }} 个合集</span>
        </div>
        <div class="switcher" role="group" aria-label="合集类型">
          <RouterLink v-for="mode in tabs" :key="mode.key" :to="indexLink(mode.key,query)"
            :class="{active:tab === mode.key}" :aria-current="tab === mode.key ? 'page' : undefined">
            <component :is="mode.icon" :size="16" aria-hidden="true"/>{{ mode.label }}
          </RouterLink>
        </div>
        <MixedSearch collections :key="tab"/>
        <button v-if="user?.admin" class="primary create" @click="create"><Plus :size="17" aria-hidden="true"/>创建合集</button>
      </template>
      <template v-else>
        <RouterLink class="back" :to="back" :aria-label="fromFavorites?'返回我的收藏':'返回系列合集'" :title="fromFavorites?'返回我的收藏':'返回系列合集'" @click.capture="returnToList"><ArrowLeft :size="20" aria-hidden="true"/></RouterLink>
        <template v-if="view">
          <h1>{{ view.name }}</h1>
          <span class="shelf-count">{{ tab === 'folders' ? view.total + ' 个系列' : collectionCount(view.total, view.editions) }}</span>
          <div class="actions">
            <SeriesFavorite v-if="view.total" :target="{id}"/>
            <RouterLink v-if="view.editions && (view.editions > view.total || allEditions)"
              :to="{query:{...route.query, page:undefined, editions:allEditions ? undefined : 'all'}}">
              <Layers :size="16" aria-hidden="true"/>{{ allEditions ? '合并版本' : '全部版本' }}
            </RouterLink>
            <RouterLink v-if="tab === 'folders'" :to="{path:'/browse-series', query:{collection:id}}">在书架浏览</RouterLink>
            <button v-if="user?.admin && view.draft" @click="draft = view.draft"><Pencil :size="16" aria-hidden="true"/>编辑合集</button>
          </div>
        </template>
      </template>
    </div>
    <p v-if="error" role="alert">{{ error }} <button v-if="error !== '找不到合集'" @click="retryLoad">重试</button></p>
    <LoadingIndicator v-else-if="!view" label="正在加载合集"/>
    <template v-else>
      <div v-if="view.aliases?.length" class="aliases" aria-label="其他名称">
        <span v-for="alias in view.aliases" :key="alias">{{ alias }}</span>
      </div>
      <BookTags v-if="view.tags?.length" :tags="view.tags" path="/collections" :query="{tab:tab==='auto'?undefined:tab}"/>
      <CatalogPagination top :page="page" :pages="pages" label="合集分页"/>
      <p v-if="!view.total" class="empty-state">{{ id ? (tab === 'folders' ? '暂无系列' : '暂无卷册') : filtered ? '没有匹配的合集' : favorites ? '暂无收藏的系列' : '暂无合集' }}</p>
      <div v-else ref="grid" class="grid" :class="{directory:tab === 'folders'}">
        <div v-for="card in view.cards" :key="typeof card.to === 'string' ? card.to : card.to.path" class="card-entry" :class="{marked:card.target}">
        <RouterLink class="card" :to="card.to" @click.capture="rememberKeyboardLink">
          <div class="card-cover">
            <img v-if="card.cover" v-nearby-cover="card.cover" alt="">
            <span v-else class="no-cover"><Folders :size="34" aria-hidden="true"/></span>
            <ReadBadge v-if="card.completed"/>
          </div>
          <strong class="card-title" :title="card.title">{{ card.title }}</strong>
          <small v-if="card.meta" class="truncate" :title="card.meta"><Layers v-if="!id" :size="14" aria-hidden="true"/> {{ card.meta }}</small>
        </RouterLink>
        <SeriesFavorite v-if="card.target" :target="card.target" :saved-name="card.title" @removed="retry++"/>
        </div>
      </div>
      <CatalogPagination :page="page" :pages="pages" label="合集分页"/>
    </template>
    <CollectionEditor v-if="draft && user?.admin" :draft="draft" @dismiss="draft = undefined" @saved="saved" @conflict="conflict"/>
  </div>
</template>

<style scoped>
.card-entry {display:contents}
.card-entry.marked {position:relative;display:grid;min-width:0}
.collection-header, .heading, .switcher, .switcher a, .back {display:flex; align-items:center; gap:10px}
.collection-header {flex-wrap:wrap; outline:none}
.heading {flex-wrap:wrap}
h1 {margin:0; overflow-wrap:anywhere; min-width:0}
.shelf-count {white-space:nowrap}
.actions {margin-left:auto; gap:8px}
.switcher {padding:3px; gap:0; background:var(--bg-input); border:1px solid var(--border-subtle); border-radius:var(--radius-md)}
.switcher a {height:32px; padding:0 10px; gap:6px; border-radius:5px; color:var(--text-secondary); font-size:14px}
.switcher a:hover, .back:hover {color:var(--accent-hover)}
.switcher .active {color:var(--accent-hover); background:var(--accent-soft)}
.aliases {display:flex; flex-wrap:wrap; gap:4px 14px; color:var(--text-secondary); font-size:13px; overflow-wrap:anywhere}
.back {width:36px; height:36px; justify-content:center; background:var(--bg-surface); border-radius:var(--radius-sm)}
.no-cover {display:grid; place-items:center; aspect-ratio:2/3; background:var(--bg-input); color:var(--text-muted); border-radius:var(--radius-sm)}
small svg {vertical-align:text-bottom; margin-right:1px}
@media (max-width:740px) {
  .heading {flex:1 1 auto}
  .create {order:1; margin-left:auto; padding-inline:10px}
  .switcher {order:2}
  .switcher a {padding-inline:9px}
  .switcher svg {display:none}
  .collection-search {order:3; max-width:none; flex-basis:220px}
  .collection-header {gap:8px}
  .actions {margin-left:0}
  h1 {font-size:22px}
}
@media (max-width:420px) {
  .heading {gap:5px}
  .shelf-count {font-size:12px}
  .switcher a {padding-inline:7px}
}
</style>
