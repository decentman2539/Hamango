<script setup lang="ts">
import {enterPanel, useDismissOutside} from './dismissOutside'
import LoadingIndicator from './LoadingIndicator.vue'
import {CircleMinus, Search, SlidersHorizontal} from '@lucide/vue'
import {creatorLabel} from './library'
import {clearShelfFilters, filterValues as queryValues, loadTagPage, tagScope, toggleTag} from './shelfFilters'
import type {ListSummary} from './readlists'
import {languageLabel} from './languageLabel'
import {computed, ref, watch, type Ref} from 'vue'
import {useRoute, useRouter, type LocationQueryRaw} from 'vue-router'
import {seriesStatuses} from './seriesStatuses'
import {user} from './session'
import {waitForBookEdits} from './bookEdits'

const props = defineProps<{revision: number}>()
const ready = defineModel<boolean>('ready', {required: true})
const route = useRoute(), router = useRouter()
const scanRevision = computed(() => props.revision)
const candidates = ref<string[]>([]), tagError = ref(false)
const tagCounts = ref<Record<string, number>>({})
const tagAliases = ref<Record<string, string>>({})
const tagRetry = ref(0)
const afterTag = ref(''), hasMoreTags = ref(false), tagsLoading = ref(false)
const panel = computed(() => route.query.filters === 'open')
const tagSearch = computed({
 get: () => typeof route.query.tagSearch === 'string' ? route.query.tagSearch : '',
 set: term => router.replace({query: {...route.query, tagSearch: term || undefined}})
})
const filterValues = (key: Parameters<typeof queryValues>[1]) => queryValues(route.query, key)
const selected = computed(() => filterValues('tag'))
const excluded = computed(() => filterValues('excludeTag'))
const stateOptions = [{value:'unread',label:'未读'},{value:'reading',label:'阅读中'},{value:'read',label:'已读'}]
const states = computed(() => filterValues('state'))
const genreKey = (value: string) => value.trim().toLowerCase()
const selectedCreators = computed(() => filterValues('creator'))
function creatorOptionLabel(token: string) {
 const separator = token.indexOf(':')
 return `${token.slice(separator + 1)} · ${creatorLabel(token.slice(0, separator))}`
}
const selectedGenres = computed(() => [...new Map(filterValues('genre').map(value => [genreKey(value), value])).values()])
const selectedGenreKeys = computed(() => new Set(selectedGenres.value.map(genreKey)))
const selectedStatuses = computed(() => filterValues('seriesStatus'))
const formatOptions = [
 {value:'zip', label:'CBZ / ZIP'},
 {value:'rar', label:'CBR / RAR'},
 {value:'pdf', label:'PDF'},
 {value:'epub', label:'EPUB'}
]
const format = computed({
 get: () => typeof route.query.format === 'string' ? route.query.format : '',
 set: value => router.push({query: {...route.query, format: value || undefined, page: undefined, seriesPage: undefined, volumePage: undefined}})
})
const formatLabel = computed(() => formatOptions.find(option => option.value === format.value)?.label || format.value)
const writer = computed(() => typeof route.query.writer === 'string' ? route.query.writer.trim() : '')
const writerInput = ref(writer.value)
function applyWriter() {
 router.push({query: {...route.query, writer: writerInput.value.trim() || undefined, page: undefined, seriesPage: undefined, volumePage: undefined}})
}
const publisher = computed(() => typeof route.query.publisher === 'string' ? route.query.publisher.trim() : '')
const publisherInput = ref(publisher.value)
function applyPublisher() {
 router.push({query: {...route.query, publisher: publisherInput.value.trim() || undefined, page: undefined, seriesPage: undefined, volumePage: undefined}})
}
const language = computed({
 get: () => typeof route.query.language === 'string' ? route.query.language : '',
 set: value => router.push({query: {...route.query, language: value || undefined, page: undefined, seriesPage: undefined, volumePage: undefined}})
})
const complete = computed({
  get: () => typeof route.query.complete === 'string' ? route.query.complete : '',
  set: value => router.push({query: {...route.query, complete: value || undefined, page: undefined, seriesPage: undefined, volumePage: undefined}})
})
const ageRating = computed({
 get: () => typeof route.query.ageRating === 'string' ? route.query.ageRating : '',
 set: value => router.push({query: {...route.query, ageRating: value || undefined, page: undefined, seriesPage: undefined, volumePage: undefined}})
})
const selectedYears = computed(() => filterValues('releaseYear'))
const ageRatingLabel = (value: string) => value === 'unrated' ? '未分级' : value + '+'
const collection = computed({
  get: () => typeof route.query.collection === 'string' ? route.query.collection : '',
  set: value => router.push({query: {...route.query, collection: value || undefined, page: undefined, seriesPage: undefined, volumePage: undefined}})
})
const readList = computed({
  get: () => typeof route.query.readList === 'string' ? route.query.readList : '',
  set: value => router.push({query: {...route.query, readList: value || undefined, page: undefined, seriesPage: undefined, volumePage: undefined}})
})
const summaryCount = computed(() =>
  states.value.length + selectedStatuses.value.length + selectedYears.value.length +
  selectedGenres.value.length + selectedCreators.value.length +
  [format, writer, publisher, language, ageRating, complete].filter(item => item.value).length)
const filterCount = computed(() => summaryCount.value + selected.value.length + excluded.value.length +
  Number(!!collection.value) + Number(!!readList.value))
const scope = computed(() => tagScope(route.params))
async function fetchShelfOptions<T>(endpoint: string, params: string | URLSearchParams, signal: AbortSignal): Promise<T[]> {
 await waitForBookEdits()
 signal.throwIfAborted()
 const response = await fetch(`${endpoint}?${params}`, {signal})
 if (!response.ok) throw new Error(`Could not load shelf options: ${response.status}`)
 return response.json()
}
// Optional fields change the height above the book grid while restoring a shelf.
const pendingOptions = ref(0)
function shelfOptions<T = string>(endpoint: string, active = () => panel.value) {
 const options = ref<T[]>([])
 const failed = ref(false)
 const retry = ref(0)
watch([active, scope, () => user.value?.id, scanRevision, panel, retry], async ([open, params, owner], previous, cleanup) => {
 if (!open || params !== previous?.[1] || owner !== previous?.[2]) options.value = []
 failed.value = false
 if (!open) return
 const controller = new AbortController()
 cleanup(() => controller.abort())
 pendingOptions.value++
 try {
  const values = await fetchShelfOptions<T>(endpoint, params, controller.signal)
  if (!controller.signal.aborted) options.value = values
 } catch {
  if (!controller.signal.aborted) failed.value = true
 } finally {
  pendingOptions.value--
 }
}, {immediate: true})
 return {options, failed, retry}
}
const {options: creators, failed: creatorsFailed, retry: retryCreators} = shelfOptions<{role:string; name:string}>('/api/shelf/creators')
const creatorOptions = computed(() => [...new Set([...creators.value.map(({role, name}) => `${role}:${name}`), ...selectedCreators.value])])
const {options: genres, failed: genresFailed, retry: retryGenres} = shelfOptions('/api/shelf/genres')
const genreOptions = computed(() => [...new Map([...selectedGenres.value, ...genres.value].map(value => [genreKey(value), value])).values()])
const {options: languages, failed: languagesFailed, retry: retryLanguages} = shelfOptions('/api/shelf/languages')
const {options: ageRatings, failed: ageRatingsFailed, retry: retryAgeRatings} = shelfOptions('/api/shelf/age-ratings')
const {options: releaseYears, failed: releaseYearsFailed, retry: retryReleaseYears} = shelfOptions('/api/shelf/release-years')
const {options: readLists, failed: readListsFailed, retry: retryReadLists} = shelfOptions<ListSummary>('/api/readlists/summaries', () => panel.value || !!readList.value)
const {options: scopedCollections, failed: collectionsFailed, retry: retryCollections} = shelfOptions<Pick<ListSummary, 'id' | 'name'>>('/api/collections/summaries', () => panel.value || !!collection.value)
const activeListName = computed(() => readLists.value.find(list => String(list.id) === readList.value)?.name)
const activeCollectionName = computed(() => scopedCollections.value.find(option => String(option.id) === collection.value)?.name)
watch([publisher, scope], ([value]) => { publisherInput.value = value })
watch([writer, scope], ([value]) => { writerInput.value = value })
function watchNameSuggestions(input: Ref<string>, selected: Ref<string>, endpoint: string, showDefaults = false) {
 const suggestions = ref<string[]>([])
 const failed = ref(false)
 const retry = ref(0)
watch([panel, scope, input, scanRevision, () => user.value?.id, retry], ([open, scopeParams, text], _, cleanup) => {
 suggestions.value = []
 failed.value = false
 const term = text.trim()
 if (!open || (!term && !showDefaults) || (term && term === selected.value)) return
 const request = new AbortController()
 const timer = window.setTimeout(async () => {
  const params = new URLSearchParams(scopeParams)
  params.set('q', term)
  try {
   const matches = await fetchShelfOptions<string>(endpoint, params, request.signal)
   if (!request.signal.aborted) suggestions.value = matches
  } catch {
   if (!request.signal.aborted) failed.value = true
  }
 }, term ? 180 : 0)
 cleanup(() => {
  window.clearTimeout(timer)
  request.abort()
 })
}, {immediate: showDefaults})
 return {suggestions, failed, retry}
}
const {suggestions: writerSuggestions, failed: writerSuggestionsFailed, retry: retryWriterSuggestions} = watchNameSuggestions(writerInput, writer, '/api/shelf/writers')
const {suggestions: publisherSuggestions, failed: publisherSuggestionsFailed, retry: retryPublisherSuggestions} = watchNameSuggestions(publisherInput, publisher, '/api/shelf/publishers', true)
function selectPublisher(name: string) {
 publisherInput.value = name
 publisherSuggestions.value = []
 applyPublisher()
}
function selectWriter(name: string) {
 writerInput.value = name
 writerSuggestions.value = []
 applyWriter()
}
const shownTags=computed(()=>[...new Set([...selected.value,...excluded.value,...candidates.value])])
const tagKey = computed(() => JSON.stringify([user.value?.id, scope.value, tagSearch.value]))
function rememberTagCount(key: string, count: number) {
 window.history.replaceState({...window.history.state, shelfTags: {key, count}}, '')
}
watch(() => route.fullPath, () => {
 // Filter changes can push a new history entry while the panel stays open.
 if (panel.value && candidates.value.length && !window.history.state?.shelfTags && !tagsLoading.value) {
  rememberTagCount(tagKey.value, candidates.value.length)
 }
}, {flush:'post'})
watch([tagKey, panel, scanRevision],()=>{
 afterTag.value=''
 candidates.value=[]
 tagCounts.value={}
 tagAliases.value={}
 hasMoreTags.value=false
})
watch([panel,scope,tagSearch,afterTag,tagRetry,scanRevision,() => user.value?.id],async ([open,scopeParams,term,after],_,onCleanup)=>{
 if(!open){
  return
 }
 const controller=new AbortController()
 onCleanup(()=>controller.abort())
 tagError.value=false
 tagsLoading.value=true
 if(!after)candidates.value=[]
 try{
  if (term.trim() && !after) {
   await new Promise(resolve => setTimeout(resolve, 140))
   controller.signal.throwIfAborted()
  }
  const key=tagKey.value
  const saved=window.history.state?.shelfTags
  const target=saved?.key===key ? saved.count : 0
  const items=after ? [...candidates.value] : []
  let cursor=after
  let more=false
  do {
   const result=await loadTagPage(scopeParams,term,cursor,controller.signal)
   if(controller.signal.aborted)return
   items.push(...result.items)
   Object.assign(tagCounts.value, result.counts)
   Object.assign(tagAliases.value, result.aliases)
   more=result.hasMore && result.items.length>0
   cursor=items[items.length-1]
  } while(more && items.length<target)
  candidates.value=items
  hasMoreTags.value=more
  rememberTagCount(key, items.length)
 }catch{if(!controller.signal.aborted)tagError.value=true}
 finally{
  if(!controller.signal.aborted){
   tagsLoading.value=false
  }
 }
},{immediate:true})
const filterButton = ref<HTMLButtonElement>()
const filterGrid = ref<HTMLElement>()
useDismissOutside(() => panel.value, () => [filterButton.value, filterGrid.value], () => {
 void router.replace({query: {...route.query, filters: undefined}})
})
async function toggleFilters() {
 if (panel.value) return closeFilters()
 const failure = await router.replace({query: {...route.query, filters: 'open'}})
 if (failure || !filterGrid.value || !filterButton.value) return
 const top = filterGrid.value.getBoundingClientRect().top
 if (top < filterButton.value.getBoundingClientRect().bottom || top >= innerHeight) {
  filterGrid.value.scrollIntoView({block:'start'})
 }
}
async function closeFilters() {
 const failure = await router.replace({query: {...route.query, filters: undefined}})
 if (!failure) filterButton.value?.focus()
}
async function applyFilterQuery(query: LocationQueryRaw, event?: MouseEvent) {
 const button = event?.currentTarget
 const keyboard = event?.detail === 0
 const failure = await router.push({query})
 if (!failure && keyboard && (document.activeElement === document.body || document.activeElement === button)) {
  filterButton.value?.focus({preventScroll: true})
 }
}
function clearFilters(event: MouseEvent) {
 return applyFilterQuery(clearShelfFilters(route.query), event)
}
function removeFilter(key: 'readList' | 'collection' | 'writer' | 'publisher' | 'ageRating' | 'complete' | 'language' | 'format', event: MouseEvent) {
 return applyFilterQuery({...route.query, [key]: undefined, page: undefined, seriesPage: undefined, volumePage: undefined}, event)
}
function toggle(key: 'tag' | 'excludeTag' | 'state' | 'seriesStatus' | 'releaseYear' | 'genre' | 'creator', value: string, event?: MouseEvent) {
 if (key === 'tag' || key === 'excludeTag') return applyFilterQuery(toggleTag(route.query,key,value), event)
 const current = filterValues(key)
 const matches = key === 'genre' ? (item: string) => genreKey(item) === genreKey(value) : (item: string) => item === value
 const adding = !current.some(matches)
 const query = {...route.query, page: undefined, seriesPage: undefined, volumePage: undefined, [key]: adding ? [...current, value] : current.filter(item => !matches(item))}
 return applyFilterQuery(query, event)
}
watch([panel, tagsLoading, tagError, pendingOptions], () => {
  ready.value = !panel.value || (!pendingOptions.value && !tagsLoading.value && !tagError.value)
}, {immediate: true})
</script>

<template>
  <div class="shelf-header" :class="{'has-cover':$slots.cover}">
    <div class="shelf-tools catalog-toolbar">
      <div class="shelf-heading catalog-title">
        <div class="catalog-heading"><slot name="heading"/></div>
        <slot name="pagination"/>
      </div>
      <div class="actions">
        <slot name="before"/>
        <button ref="filterButton" title="筛选" aria-controls="shelf-filters" @keydown.tab="enterPanel" @keydown.esc="panel && closeFilters()" :aria-label="filterCount ? '筛选 · '+filterCount : '筛选'" @click="toggleFilters" :aria-expanded="panel">
          <SlidersHorizontal :size="16" aria-hidden="true"/><span class="filter-label">筛选</span>{{filterCount ? " · "+filterCount : ""}}
        </button>
        <button v-if="filterCount" @click="clearFilters">清除筛选</button>
        <slot name="after"/>
      </div>
    </div>
    <div v-if="$slots.summary" class="shelf-details">
      <slot name="cover"/>
      <div class="shelf-summary"><slot name="summary"/></div>
    </div>
  </div>
  <div v-if="(!panel && summaryCount) || writer" class="active-filters" role="group" aria-label="当前筛选">
    <button v-if="writer" type="button" class="chip" :aria-label="'移除作者 '+writer"
      @click="removeFilter('writer', $event)">{{writer}} ×</button>
    <button v-for="option in stateOptions.filter(option => !panel && states.includes(option.value))" :key="option.value" class="chip"
      :aria-label="'移除阅读状态 '+option.label" @click="toggle('state', option.value, $event)">{{option.label}} ×</button>
    <button v-for="status in panel ? [] : selectedStatuses" :key="'status:'+status" class="chip"
      :aria-label="'移除出版状态 '+(seriesStatuses[status] || status)" @click="toggle('seriesStatus', status, $event)">{{seriesStatuses[status] || status}} ×</button>
    <template v-if="!panel">
      <button v-for="creator in selectedCreators" :key="creator" class="chip" :aria-label="'移除创作者 '+creatorOptionLabel(creator)" @click="toggle('creator', creator, $event)">{{creatorOptionLabel(creator)}} ×</button>
      <button v-for="genre in selectedGenres" :key="'genre:'+genre" class="chip" :aria-label="'移除题材 '+genre" @click="toggle('genre', genre, $event)">{{genre}} ×</button>
      <button v-for="year in selectedYears" :key="year" class="chip" :aria-label="'移除发行年份 '+year" @click="toggle('releaseYear', year, $event)">{{year}} ×</button>
    </template>
    <button v-if="!panel && complete" class="chip" aria-label="移除收齐状态筛选" @click="removeFilter('complete', $event)">{{complete === 'true' ? '已收齐' : '未收齐'}} ×</button>
    <button v-if="!panel && ageRating" class="chip" aria-label="移除年龄分级筛选" @click="removeFilter('ageRating', $event)">{{ageRatingLabel(ageRating)}} ×</button>
    <button v-if="!panel && language" class="chip" aria-label="移除语言筛选" @click="removeFilter('language', $event)">{{languageLabel(language)}} ×</button>
    <button v-if="!panel && publisher" type="button" class="chip" :aria-label="'移除出版社 '+publisher"
      @click="removeFilter('publisher', $event)">{{publisher}} ×</button>
    <button v-if="!panel && format" class="chip" :aria-label="'移除文件格式 '+formatLabel" @click="removeFilter('format', $event)">{{formatLabel}} ×</button>
  </div>
  <slot/>
<div v-if="collection || readList" class="active-filters">
  <button v-if="readList" type="button" class="chip" :aria-label="activeListName ? '移除书单筛选 ' + activeListName : '移除书单筛选'"
    @click="removeFilter('readList', $event)">{{activeListName || '书单'}} ×</button>
  <button v-if="collection" type="button" class="chip" :aria-label="activeCollectionName ? '移除合集筛选 ' + activeCollectionName : '移除合集筛选'"
    @click="removeFilter('collection', $event)">{{activeCollectionName || '合集'}} ×</button>
</div>
<div v-if="panel" id="shelf-filters" ref="filterGrid" class="filter-grid" @keydown.esc.prevent.stop="closeFilters">
<slot name="extra"/>
<fieldset class="shelf-filter tag-filter">
  <legend>标签</legend>
  <label class="tag-search">
    <Search :size="16" aria-hidden="true"/>
    <input type="search" aria-label="搜索标签" placeholder="搜索标签" v-model="tagSearch">
  </label>
  <div class="tag-options" :aria-busy="tagsLoading">
    <span v-for="tag in shownTags" :key="tag" class="tag-option"
      :class="{included:selected.includes(tag), excluded:excluded.includes(tag)}" :title="tagAliases[tag]">
      <label>
        <input type="checkbox" :aria-label="tag" :checked="selected.includes(tag)" @change="toggle('tag',tag)">
        <span>{{tag}}</span>
      </label>
      <span v-if="tagCounts[tag]" class="tag-count">{{tagCounts[tag]}}</span>
      <button type="button" :aria-label="'排除 '+tag" :title="'排除 '+tag" :aria-pressed="excluded.includes(tag)" @click="toggle('excludeTag',tag)">
        <CircleMinus :size="15" aria-hidden="true"/>
      </button>
    </span>
    <button v-if="tagError" @click="tagRetry++">重新加载标签</button>
    <LoadingIndicator v-else-if="tagsLoading" inline label="正在查找标签"/>
    <button v-else-if="hasMoreTags" class="more-tags" @click="afterTag=candidates[candidates.length-1]">更多标签</button>
    <span v-else-if="!candidates.length">{{tagSearch?'没有匹配的标签':'尚无标签'}}</span>
  </div>
</fieldset>
<fieldset v-if="panel && (scopedCollections.length || collection || collectionsFailed)" class="shelf-filter compact-filter">
  <legend>合集</legend>
  <div v-if="collectionsFailed"><span role="status">无法加载合集</span> <button type="button" @click="retryCollections++">重试合集</button></div>
  <select v-model="collection" aria-label="合集筛选">
    <option value="">全部合集</option>
    <option v-if="collection && !scopedCollections.some(option => String(option.id) === collection)" :value="collection">当前合集</option>
    <option v-for="option in scopedCollections" :key="option.id" :value="String(option.id)">{{option.name}}</option>
  </select>
</fieldset>
<fieldset v-if="panel && (readLists.length || readList || readListsFailed)" class="shelf-filter compact-filter">
  <legend>书单</legend>
  <div v-if="readListsFailed"><span role="status">无法加载书单</span> <button type="button" @click="retryReadLists++">重试书单</button></div>
  <select v-model="readList" aria-label="书单筛选">
    <option value="">全部书单</option>
    <option v-if="readList && !readLists.some(list => String(list.id) === readList)" :value="readList">当前书单</option>
    <option v-for="list in readLists" :key="list.id" :value="String(list.id)">{{list.name}}</option>
  </select>
</fieldset>
<fieldset v-if="panel" class="shelf-filter status-filter"><legend>阅读状态</legend><label v-for="option in stateOptions" :key="option.value"><input type="checkbox" :checked="states.includes(option.value)" @change="toggle('state',option.value)">{{option.label}}</label></fieldset>
<fieldset v-if="panel" class="shelf-filter status-filter">
  <legend>出版状态</legend>
  <label v-for="(label, value) in seriesStatuses" :key="value">
    <input type="checkbox" :checked="selectedStatuses.includes(value)" @change="toggle('seriesStatus', value)">{{label}}
  </label>
</fieldset>
<fieldset v-if="panel" class="shelf-filter compact-filter">
  <legend>文件格式</legend>
  <select v-model="format" aria-label="文件格式">
    <option value="">全部格式</option>
    <option v-for="option in formatOptions" :key="option.value" :value="option.value">{{option.label}}</option>
  </select>
</fieldset>
<fieldset v-if="panel && (creatorOptions.length || creatorsFailed)" class="shelf-filter">
  <legend>创作者</legend>
  <div v-if="creatorsFailed"><span role="status">无法加载创作者</span> <button type="button" @click="retryCreators++">重试创作者</button></div>
  <div class="year-options creator-options">
    <label v-for="creator in creatorOptions" :key="creator">
      <input type="checkbox" :checked="selectedCreators.includes(creator)" @change="toggle('creator', creator)"> {{creatorOptionLabel(creator)}}
    </label>
  </div>
</fieldset>
<fieldset v-if="panel && (genres.length || selectedGenres.length || genresFailed)" class="shelf-filter">
  <legend>题材</legend>
  <div v-if="genresFailed"><span role="status">无法加载题材</span> <button type="button" @click="retryGenres++">重试题材</button></div>
  <div class="year-options">
    <label v-for="genre in genreOptions" :key="genre">
      <input type="checkbox" :checked="selectedGenreKeys.has(genreKey(genre))" @change="toggle('genre', genre)"> {{genre}}
    </label>
  </div>
</fieldset>
<fieldset v-if="panel && (releaseYears.length || selectedYears.length || releaseYearsFailed)" class="shelf-filter">
  <legend>发行年份</legend>
  <div v-if="releaseYearsFailed"><span role="status">无法加载发行年份</span> <button type="button" @click="retryReleaseYears++">重试发行年份</button></div>
  <div class="year-options">
    <label v-for="year in new Set([...releaseYears, ...selectedYears])" :key="year">
      <input type="checkbox" :checked="selectedYears.includes(year)" @change="toggle('releaseYear', year)"> {{year}}
    </label>
  </div>
</fieldset>
<fieldset v-if="panel" class="shelf-filter compact-filter">
  <legend>收齐状态</legend>
  <select v-model="complete" aria-label="收齐状态">
    <option value="">全部</option>
    <option value="true">已收齐</option>
    <option value="false">未收齐</option>
  </select>
</fieldset>
<fieldset v-if="panel && (ageRatings.length || ageRating || ageRatingsFailed)" class="shelf-filter compact-filter">
  <legend>年龄分级</legend>
  <div v-if="ageRatingsFailed"><span role="status">无法加载年龄分级</span> <button type="button" @click="retryAgeRatings++">重试年龄分级</button></div>
  <select v-model="ageRating" aria-label="年龄分级筛选">
    <option value="">全部分级</option>
    <option v-for="option in new Set([...ageRatings, ...(ageRating ? [ageRating] : [])])" :key="option" :value="option">{{ageRatingLabel(option)}}</option>
  </select>
</fieldset>
<fieldset v-if="panel && (languages.length || language || languagesFailed)" class="shelf-filter compact-filter">
  <legend>语言</legend>
  <div v-if="languagesFailed"><span role="status">无法加载语言</span> <button type="button" @click="retryLanguages++">重试语言</button></div>
  <select v-model="language" aria-label="语言筛选">
    <option value="">全部语言</option>
    <option v-for="option in new Set([...languages, ...(language ? [language] : [])])" :key="option" :value="option">{{languageLabel(option)}}</option>
  </select>
</fieldset>
<fieldset v-if="panel" class="shelf-filter">
  <legend>出版社</legend>
  <form class="name-filter" @submit.prevent="applyPublisher">
    <input v-model="publisherInput" type="search" aria-label="出版社全名" placeholder="出版社全名">
    <button>按出版社筛选</button>
  </form>
  <div v-if="publisherSuggestionsFailed"><span role="status">无法加载出版社建议</span> <button type="button" @click="retryPublisherSuggestions++">重试出版社建议</button></div>
  <div v-if="publisherSuggestions.length" class="active-filters" role="group" aria-label="出版社建议">
    <button v-for="name in publisherSuggestions" :key="name" type="button" @click="selectPublisher(name)">{{name}}</button>
  </div>
</fieldset>
<fieldset v-if="panel" class="shelf-filter">
  <legend>作者</legend>
  <form class="name-filter" @submit.prevent="applyWriter">
    <input v-model="writerInput" type="search" aria-label="作者全名" placeholder="作者全名">
    <button>按作者筛选</button>
  </form>
  <div v-if="writerSuggestionsFailed"><span role="status">无法加载作者建议</span> <button type="button" @click="retryWriterSuggestions++">重试作者建议</button></div>
  <div v-if="writerSuggestions.length" class="active-filters" role="group" aria-label="作者建议">
    <button v-for="name in writerSuggestions" :key="name" type="button" @click="selectWriter(name)">{{name}}</button>
  </div>
</fieldset>

</div>
</template>

<style scoped>
.name-filter { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.active-filters { display: flex; flex-wrap: wrap; gap: 6px; margin-top: 8px; }
.filter-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 6px 10px; margin-block: 8px; }
.shelf-filter { min-inline-size: 0; grid-column: 1 / -1; margin: 0; padding: 6px 12px 10px; font-size:14px; }
.compact-filter { grid-column: auto; }
.compact-filter select { width: 100%; min-height: 36px; }
.active-filters > button { max-inline-size: 100%; overflow-wrap: anywhere; }
.active-filters .chip { margin: 0; max-width: 100%; overflow-wrap: anywhere; }
.shelf-header, .shelf-details {display:contents}
/* A long series keeps only the controls pinned. The cover scrolls with its metadata. */
.has-cover:not(:has(.catalog-pagination)), .has-cover:has(.catalog-pagination) .shelf-details {
 display:grid; grid-template-columns:auto minmax(0,1fr); gap:12px 18px; align-items:start
}
.has-cover:not(:has(.catalog-pagination)) :slotted(img) {grid-area:1/1/3/2}
.has-cover:has(.catalog-pagination) .shelf-details {margin-top:14px}
.shelf-tools,.actions {display:flex; align-items:center; flex-wrap:wrap; gap:8px; min-width:0}
.shelf-heading {flex:1 1 auto}
.shelf-summary {min-width:0; display:grid; gap:12px; align-self:start}
.actions :slotted(button),.actions button {height:40px}
@media(max-width:700px) {
 .shelf-heading:has(.catalog-pagination) + .actions {margin-top:8px}
 .has-cover:not(:has(.catalog-pagination)) :slotted(img) {grid-row:1}
 .has-cover:not(:has(.catalog-pagination)) .shelf-summary {grid-column:1/-1}
 .shelf-heading {flex-basis:100%}
 .actions {gap:6px}
 .filter-label {display:none}
 button[title="筛选"] {padding:0 11px}
}
.tag-search {position:relative; display:flex; align-items:center; margin:0 0 6px; max-width:28rem}
.tag-search svg {position:absolute; left:11px; color:var(--text-muted); pointer-events:none}
.tag-search input {min-width:0; width:100%; padding:6px 8px 6px 34px}
.tag-options {display:flex; flex-wrap:wrap; align-items:center; gap:6px; max-height:17rem; overflow:auto; padding:2px; font-size:13px; color:var(--text-secondary)}
.tag-option {display:flex; align-items:center; max-width:100%; border:1px solid var(--border-strong); border-radius:var(--radius-md); background:var(--bg-elevated); color:var(--text-primary)}
.tag-option:hover {border-color:var(--text-muted)}
.tag-option.included {background:var(--accent-soft); border-color:var(--accent); color:var(--accent-hover)}
.tag-option.excluded {background:#ef444419; border-color:var(--danger); color:var(--error)}
.tag-option label {display:flex; align-items:center; gap:6px; padding:5px 7px 5px 9px; margin:0; min-width:0; overflow-wrap:anywhere; cursor:pointer; font-size:inherit; color:inherit}
.tag-option input {margin:0; flex-shrink:0; accent-color:var(--accent)}
.tag-count {font-size:12px; font-variant-numeric:tabular-nums; color:var(--text-secondary)}
.tag-option button {display:grid; place-items:center; width:30px; height:30px; min-height:0; flex:none; padding:0; background:transparent; color:var(--text-muted); border:0}
.tag-option button:is(:hover,[aria-pressed="true"]) {color:var(--error); background:#ef44441a}
.more-tags {padding:5px 10px; font-size:inherit; color:var(--accent)}
@media (pointer:coarse) {
 .tag-option button {width:38px; height:38px}
 .tag-option label {padding-block:9px}
}
.year-options {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(5rem, 1fr));
  gap: 4px 8px;
  max-height: 10rem;
  overflow: auto;
  padding: 4px;
}
.year-options label { margin: 0; min-height: 32px; overflow-wrap: anywhere; }
.creator-options { grid-template-columns: repeat(auto-fit, minmax(min(9rem, 100%), 1fr)); }
@media (max-width: 600px) {

  .shelf-filter { padding: 8px; }
  .status-filter > label { min-height: 36px; }
}
</style>
