<script setup lang="ts">
import {languageLabel} from './languageLabel'
import {computed, nextTick, ref, watch} from 'vue'
import {seriesStatuses as statuses} from './seriesStatuses'
import {seriesCoverURL} from './library'
import SeriesCoverButton from './SeriesCoverButton.vue'
import {X, Save} from '@lucide/vue'

const props = defineProps<{library:string;series:string;revision:number}>()
const endpoint = computed(() => '/api/series/metadata?' + new URLSearchParams({library:props.library, series:props.series}))
interface SeriesLink {label:string;url:string}
interface Metadata {genres:string[]|null;links:SeriesLink[]|null;alternateTitles:string[]|null;summary:string;publisher:string;language:string;status:string;ageRating:number|null;totalBookCount:number|null;readingDirection: keyof typeof readingDirections | ''}
const readingDirections = {ltr:'从左到右', rtl:'从右到左', vertical:'竖向翻页', webtoon:'连续滚动'}
const stored = ref<Metadata>()
const draft = ref<Metadata>()
const alternateTitles = ref('')
const genres = ref('')
const dialog = ref<HTMLDialogElement>()
const expanded = ref(false)
const longSummary = computed(() => (stored.value?.summary.length ?? 0) > 90 || /\n.*\n/.test(stored.value?.summary ?? ''))
async function edit() {
  const metadata=stored.value
  if (!metadata) return
  draft.value = {...metadata, links: metadata.links?.map(link => ({...link})) ?? []}
  genres.value = metadata.genres?.join('\n') ?? ''
  alternateTitles.value = metadata.alternateTitles?.join('\n') ?? ''
  await nextTick()
  dialog.value?.showModal()
}
defineExpose({ready:computed(()=>!!stored.value), edit})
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
    if (JSON.stringify({...draft.value, alternateTitles: alternateTitles.value.split('\n'), genres: genres.value.split('\n')}) === submitted) dialog.value?.close()
  } catch { error.value = '无法保存系列资料' }
  finally { busy.value = false }
}
watch(()=>props.revision, () => { if (!draft.value) void load() }, {immediate:true})
</script>
<template>
<dialog ref="dialog" aria-label="编辑系列资料" @cancel="busy && $event.preventDefault()" @close="draft=undefined;error=''">
  <template v-if="draft">
    <header><h2>编辑系列资料</h2><button aria-label="关闭" title="关闭" :disabled="busy" @click="dialog?.close()"><X :size="18" aria-hidden="true"/></button></header>
    <div class="cover-tools">
      <img :src="seriesCoverURL(library,series)" alt="当前系列封面">
      <div><strong>系列封面</strong> <small>更改立即生效</small>
        <SeriesCoverButton :library="Number(library)" :series="series" book-id=""/>
      </div>
    </div>
    <form @submit.prevent="save">
    <label class="wide">简介<textarea v-model="draft.summary" rows="4"></textarea></label>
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
    <footer>
      <p v-if="error" role="alert">{{error}}</p>
      <button type="button" :disabled="busy" @click="dialog?.close()">取消</button>
      <button class="primary" :disabled="busy"><Save :size="16" aria-hidden="true"/>保存系列资料</button>
    </footer>
    </form>
  </template>
</dialog>
<template v-if="stored">
    <div v-if="stored.summary" class="description">
      <p class="series-summary" :class="{collapsed:longSummary && !expanded}">{{stored.summary}}</p>
      <button v-if="longSummary" :aria-expanded="expanded" @click="expanded=!expanded">{{expanded ? '收起简介' : '展开简介'}}</button>
    </div>
    <dl v-if="stored.alternateTitles?.length || stored.publisher || stored.genres?.length || stored.language || stored.ageRating != null || stored.totalBookCount != null || stored.readingDirection || stored.status"><template v-if="stored.alternateTitles?.length"><dt>别名</dt><dd v-for="title in stored.alternateTitles" :key="title" class="series-summary">{{title}}</dd></template><template v-if="stored.publisher"><dt>出版社</dt><dd><RouterLink :to="{path: '/browse-series/' + library, query: {publisher: stored.publisher, filters: 'open'}}">{{stored.publisher}}</RouterLink></dd></template>
    <template v-if="stored.genres?.length"><dt>题材</dt><dd v-for="genre in stored.genres" :key="genre"><RouterLink :to="{path: '/browse-series/' + library, query: {genre, filters: 'open'}}">{{genre}}</RouterLink></dd></template>
    <template v-if="stored.language"><dt>语言</dt><dd><RouterLink :to="{path: '/browse-series/' + library, query: {language: stored.language, filters: 'open'}}">{{languageLabel(stored.language)}}</RouterLink></dd></template>
    <template v-if="stored.ageRating != null"><dt>年龄分级</dt><dd>{{stored.ageRating}}+</dd></template>
    <template v-if="stored.totalBookCount != null"><dt>预计总卷数</dt><dd>{{stored.totalBookCount}} 卷</dd></template>
    <template v-if="stored.readingDirection"><dt>默认阅读方向</dt><dd>{{readingDirections[stored.readingDirection]}}</dd></template>
    <template v-if="stored.status"><dt>出版状态</dt><dd><RouterLink :to="{path: '/browse-series/' + library, query: {seriesStatus: stored.status, filters: 'open'}}">{{statuses[stored.status]}}</RouterLink></dd></template></dl>
    <ul v-if="stored.links?.length" class="series-link-list">
      <li v-for="(link, index) in stored.links" :key="index"><a :href="link.url" target="_blank" rel="noopener noreferrer">{{link.label}}</a></li>
    </ul>
</template>
<p v-if="error && !draft" role="alert">{{error}} <button @click="load">重试</button></p>
</template>

<style scoped>
dialog { width:min(680px,94vw); max-height:90dvh; color:inherit; background:var(--bg-surface); border:1px solid var(--border-strong); border-radius:var(--radius-lg); padding:0 20px; }
dialog::backdrop { background:#000a; }
header,footer,.cover-tools { display:flex; align-items:center; gap:12px; padding:14px 0; }
header,footer { position:sticky; z-index:1; background:var(--bg-surface); }
header { top:0; justify-content:space-between; }
footer { bottom:0; justify-content:flex-end; border-top:1px solid var(--border-subtle); flex-wrap:wrap; }
footer p { width:100%; margin:0; }
h2 { font-size:19px; margin:0; }
.cover-tools { padding-top:0; align-items:flex-start; }
.cover-tools > div { min-width:0; }
.cover-tools img { width:76px; aspect-ratio:2/3; object-fit:cover; border-radius:var(--radius-sm); }
form { display:grid; grid-template-columns:repeat(2,minmax(0,1fr)); gap:12px; }
form label { display:grid; gap:5px; min-width:0; flex:1 1 160px; }
form :is(input,select,textarea) { width:100%; min-width:0; }
.wide,fieldset,footer { grid-column:1/-1; }
fieldset { border:1px solid var(--border-strong); border-radius:var(--radius-sm); }
dl { display:flex; flex-wrap:wrap; align-items:baseline; gap:4px 8px; font-size:14px; }
dl,dd,.series-link-list,.series-summary { margin:0; }
dt,small,.description { color:var(--text-secondary); }
dt:not(:first-child) { margin-left:8px; }
dd { overflow-wrap:anywhere; }
.description { max-width:76ch; font-size:14px; }
.collapsed { display:-webkit-box; -webkit-box-orient:vertical; -webkit-line-clamp:2; overflow:hidden; }
.description button { color:var(--accent); background:none; border:0; padding:0; }
@media (max-width:520px) {
  form { grid-template-columns:minmax(0,1fr); }
  dialog { padding-inline:12px; }
  .cover-tools img { width:58px; }
}
.series-summary {
  white-space: pre-line;
  overflow-wrap: anywhere;
}
.series-links { min-inline-size: 0; }
.series-link-fields { display: flex; flex-wrap: wrap; align-items: end; gap: 8px; margin-bottom: 8px; }
.series-link-list { display: flex; flex-wrap: wrap; gap: 8px 16px; list-style: none; padding: 0; overflow-wrap: anywhere; }
</style>
