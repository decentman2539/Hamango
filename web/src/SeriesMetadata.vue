<script setup lang="ts">
import {languageLabel} from './languageLabel'
import {computed, onMounted, ref} from 'vue'
import {seriesStatuses as statuses} from './seriesStatuses'
import {user} from './session'

const props = defineProps<{library:string;series:string}>()
const endpoint = computed(() => '/api/series/metadata?' + new URLSearchParams(props))
interface SeriesLink {label:string;url:string}
interface Metadata {genres:string[]|null;links:SeriesLink[]|null;alternateTitles:string[]|null;summary:string;publisher:string;language:string;status:string;ageRating:number|null;totalBookCount:number|null;readingDirection: keyof typeof readingDirections | ''}
const readingDirections = {ltr:'从左到右', rtl:'从右到左', vertical:'竖向翻页', webtoon:'连续滚动'}
const stored = ref<Metadata>()
const draft = ref<Metadata>()
const alternateTitles = ref('')
const genres = ref('')
function edit(metadata: Metadata) {
  draft.value = {...metadata, links: metadata.links?.map(link => ({...link})) ?? []}
  genres.value = metadata.genres?.join('\n') ?? ''
  alternateTitles.value = metadata.alternateTitles?.join('\n') ?? ''
}
const error = ref('')
const busy = ref(false)
function optionalNumber(event: Event) {
  const input = event.target as HTMLInputElement
  return input.value === '' ? null : input.valueAsNumber
}
async function load() {
  error.value = ''
  try {
    const response = await fetch(endpoint.value)
    if (!response.ok) throw Error()
    stored.value = await response.json()
  } catch { error.value = '无法读取系列资料' }
}
async function save() {
  if (busy.value || !draft.value) return
  const submitted = JSON.stringify({...draft.value, alternateTitles: alternateTitles.value.split('\n'), genres: genres.value.split('\n')})
  busy.value = true
  error.value = ''
  try {
    const response = await fetch(endpoint.value, {method:'PUT',headers:{'Content-Type':'application/json'},body:submitted})
    if (response.status === 400) {
      error.value = (await response.text()).trim() || '无法保存系列资料'
      return
    }
    if (!response.ok) throw Error()
    stored.value = await response.json()
    if (JSON.stringify({...draft.value, alternateTitles: alternateTitles.value.split('\n'), genres: genres.value.split('\n')}) === submitted) draft.value = undefined
  } catch { error.value = '无法保存系列资料' }
  finally { busy.value = false }
}
onMounted(load)
</script>
<template>
<section class="metadata">
  <form v-if="draft" @submit.prevent="save">
    <label>简介<textarea v-model="draft.summary" rows="4"></textarea></label>
    <label>题材<textarea v-model="genres" rows="2" placeholder="每行一个题材"></textarea></label>
    <label>别名<textarea v-model="alternateTitles" rows="2" placeholder="每行一个别名"></textarea></label>
    <label>出版社<input v-model.trim="draft.publisher"></label>
    <label>语言<input v-model.trim="draft.language"></label>
    <label>年龄分级<input type="number" min="0" step="1" :value="draft.ageRating ?? ''" @input="draft.ageRating = optionalNumber($event)"></label>
    <label>预计总卷数<input type="number" min="1" step="1" :value="draft.totalBookCount ?? ''" @input="draft.totalBookCount = optionalNumber($event)"></label>
    <label>默认阅读方向<select v-model="draft.readingDirection"><option value="">使用个人设置</option><option v-for="(label, value) in readingDirections" :key="value" :value="value">{{label}}</option></select></label>
    <label>出版状态<select v-model="draft.status"><option value="">未指定</option><option v-for="(label,key) in statuses" :key="key" :value="key">{{label}}</option></select></label>
    <fieldset class="series-links">
      <legend>链接</legend>
      <div v-for="(link, index) in draft.links" :key="index" class="series-link-fields">
        <label>链接名称<input v-model.trim="link.label" required></label>
        <label>链接地址<input v-model.trim="link.url" type="url" required></label>
        <button type="button" @click="draft.links?.splice(index, 1)">移除链接</button>
      </div>
      <button type="button" @click="draft.links?.push({label:'', url:''})">添加链接</button>
    </fieldset>
    <button :disabled="busy">保存系列资料</button> <button type="button" :disabled="busy" @click="draft=undefined;error=''">取消</button>
  </form>
  <template v-else-if="stored">
    <p v-if="stored.summary" class="series-summary">{{stored.summary}}</p>
    <dl><template v-if="stored.alternateTitles?.length"><dt>别名</dt><dd v-for="title in stored.alternateTitles" :key="title" class="series-summary">{{title}}</dd></template><template v-if="stored.publisher"><dt>出版社</dt><dd><RouterLink :to="{path: '/browse-series/' + library, query: {publisher: stored.publisher, filters: 'open'}}">{{stored.publisher}}</RouterLink></dd></template>
    <template v-if="stored.genres?.length"><dt>题材</dt><dd v-for="genre in stored.genres" :key="genre"><RouterLink :to="{path: '/browse-series/' + library, query: {genre, filters: 'open'}}">{{genre}}</RouterLink></dd></template>
    <template v-if="stored.language"><dt>语言</dt><dd><RouterLink :to="{path: '/browse-series/' + library, query: {language: stored.language, filters: 'open'}}">{{languageLabel(stored.language)}}</RouterLink></dd></template>
    <template v-if="stored.ageRating != null"><dt>年龄分级</dt><dd>{{stored.ageRating}}+</dd></template>
    <template v-if="stored.totalBookCount != null"><dt>预计总卷数</dt><dd>{{stored.totalBookCount}} 卷</dd></template>
    <template v-if="stored.readingDirection"><dt>默认阅读方向</dt><dd>{{readingDirections[stored.readingDirection]}}</dd></template>
    <template v-if="stored.status"><dt>出版状态</dt><dd><RouterLink :to="{path: '/browse-series/' + library, query: {seriesStatus: stored.status, filters: 'open'}}">{{statuses[stored.status]}}</RouterLink></dd></template></dl>
    <ul v-if="stored.links?.length" class="series-link-list">
      <li v-for="(link, index) in stored.links" :key="index"><a :href="link.url" target="_blank" rel="noopener noreferrer">{{link.label}}</a></li>
    </ul>
    <button v-if="user?.admin" @click="edit(stored)">编辑系列资料</button>
  </template>
  <p v-if="error" role="alert">{{error}} <button v-if="!stored" @click="load">重试</button></p>
</section>
</template>

<style scoped>
.series-summary {
  white-space: pre-line;
  overflow-wrap: anywhere;
}
.series-links { min-inline-size: 0; }
.series-link-fields { display: flex; flex-wrap: wrap; align-items: end; gap: 8px; margin-bottom: 8px; }
.series-link-list { display: flex; flex-wrap: wrap; gap: 8px 16px; list-style: none; padding: 0; overflow-wrap: anywhere; }
</style>
