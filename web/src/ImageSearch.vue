<script setup lang="ts">
import {computed, onMounted, onUnmounted, ref, watch} from 'vue'
import {useRoute, useRouter} from 'vue-router'
import {BookOpen, ChevronRight, ImagePlus, RotateCw, X} from '@lucide/vue'
import LoadingIndicator from './LoadingIndicator.vue'
import PageThumbnail from './PageThumbnail.vue'
import {pagePreviewURL} from './bookDetail'
import {cardSeries, libraries} from './library'
import {accountError, connectionError, user} from './session'

type Status = {libraries:string[]; enabled:boolean; building:boolean; indexed:number; total:number; failed:number}
type Match = {id:string; title:string; series:string; page:number}
type Action = 'scope' | 'status' | 'index' | 'search'
const props = defineProps<{picture:File | null}>()
const emit = defineEmits<{dismiss:[]; select:[file:File]}>()
const router = useRouter(), route = useRoute()
// Hits can be outside the current reading list. Preserve the shelf without
// treating the result as a list member in the reader.
const origin = route.meta.volumeShelf && !route.query.readList ? {shelf:route.fullPath} : undefined
const picker = ref<HTMLInputElement>()
const preview = ref('')
const status = ref<Status>()
const result = ref<Status & {matches:Match[]}>()
const busy = ref<Action>()
const error = ref('')
const retry = ref<Action>()
const visible = ref(!document.hidden)
const more = computed(()=>status.value && result.value &&
  (status.value.indexed > result.value.indexed || status.value.failed < result.value.failed))
let current:AbortController | undefined

function choose() {
  const field = picker.value!
  if (field.files?.length) emit('select',field.files[0])
  field.value = ''
}
function read(match:Match) {
  emit('dismiss')
  void router.push({name:'reader',params:{id:match.id},query:origin,state:{previewPage:match.page}})
}
function visibility() { visible.value = !document.hidden }
onMounted(()=>document.addEventListener('visibilitychange',visibility))
onUnmounted(()=>{
  current?.abort()
  document.removeEventListener('visibilitychange',visibility)
})

async function send(action:Action):Promise<void> {
  current?.abort()
  const request = current = new AbortController()
  busy.value = action
  if (action==='search') result.value = undefined
  error.value = ''
  retry.value = undefined
  try {
    const read = action==='status' || action==='scope'
    const path = '/api/image-search' + (read ? '/status' : action==='index' ? '/index' : '')
    const response = await fetch(path,{
      method:read ? 'GET' : 'POST',
      body:action==='search' ? props.picture : undefined,
      signal:request.signal,
    })
    if (!response.ok) {
      const reason = await accountError(response)
      if (request.signal.aborted) return
      if (response.status===401 || response.status===403) {
        status.value = result.value = undefined
      }
      if (response.status>=500 || response.status===429) retry.value = action
      error.value = reason
      return
    }
    const data = await response.json()
    if (request.signal.aborted) return
    if (JSON.stringify(status.value?.libraries) !== JSON.stringify(data.libraries)) result.value = undefined
    status.value = data
    if (action==='search') result.value = data
    // Only a newly supplied picture initiates a search, never a progress poll.
    if (action==='scope' && data.enabled && data.indexed) return send('search')
  } catch {
    if (!request.signal.aborted) {
      error.value = connectionError
      retry.value = action
    }
  } finally {
    if (!request.signal.aborted) busy.value = undefined
  }
}

// Keep an open search panel in sync with changes on the management page.
watch(() => JSON.stringify(libraries.value.filter(l=>l.imageSearch).map(l=>[l.id,l.name])), ()=>{
  result.value = status.value = undefined
  void send(busy.value==='scope' ? 'scope' : 'status')
})

// Only poll counts. New books become searchable without resending a screenshot.
watch([status,busy,error,visible], ([index,action,problem,shown],_,cleanup)=>{
  if (!index?.building || action || problem || !shown) return
  const timer = window.setTimeout(()=>send('status'),4000)
  cleanup(()=>clearTimeout(timer))
})
watch(()=>props.picture,(file,_,cleanup)=>{
  current?.abort()
  busy.value = retry.value = undefined
  result.value = status.value = undefined
  preview.value = error.value = ''
  if (!file) return void send('status')
  if (!['image/png','image/jpeg','image/webp'].includes(file.type)) {
    error.value = '请选择 PNG、JPEG 或 WebP 图片'
    return
  }
  if (file.size>12*1024*1024) {
    error.value = '图片不能超过 12 MiB，请裁剪后重试'
    return
  }
  const url = preview.value = URL.createObjectURL(file)
  cleanup(()=>URL.revokeObjectURL(url))
  void send('scope')
},{immediate:true})
</script>

<template>
  <section aria-label="以图搜漫" @keydown.esc="emit('dismiss')">
    <div class="image-search">
      <input type="file" ref="picker" accept="image/png,image/jpeg,image/webp" hidden @change="choose">
      <div class="query">
        <img v-if="preview" :src="preview" alt="搜索图片">
        <div class="tools">
          <button @click="picker?.click()"><ImagePlus :size="16"/>{{preview ? '换图' : '选择图片'}}</button>
          <button v-if="preview && status?.indexed && !error && !busy && (more || result?.building || !result?.indexed)"
            class="primary" @click="send('search')"><RotateCw :size="15"/>重新搜索</button>
          <small v-if="!preview">或在搜索框粘贴整页、局部截图</small>
          <LoadingIndicator v-if="busy && (busy!=='status' || !status)" inline
            :label="busy==='search' ? '正在搜索' : '正在读取索引状态'"/>
        </div>
        <button class="close" aria-label="关闭以图搜漫" title="关闭以图搜漫" @click="emit('dismiss')"><X :size="18"/></button>
      </div>
      <div v-if="error" role="alert" class="tools">
        {{error}}<button v-if="retry" @click="send(retry)">重试</button>
      </div>
      <template v-if="status && retry!=='index'">
        <p class="scope" v-if="status.enabled">搜索范围：{{status.libraries.join('、')}}</p>
        <p v-if="!status.enabled" role="status">暂无可搜索的书库。</p>
        <p v-else-if="!status.total">暂无可搜索的漫画。</p>
        <div v-else-if="status.building || status.indexed < status.total || status.failed || more" class="tools" role="status">
          <small v-if="status.building || status.indexed < status.total">
            {{status.building ? '正在建立索引 · ' : ''}}可搜 {{status.indexed}} / {{status.total}} 本
          </small>
          <RouterLink v-if="status.building && user?.admin" to="/tasks" @click="emit('dismiss')">查看后台任务</RouterLink>
          <small v-if="status.failed">有 {{status.failed}} 卷未能完整索引</small>
          <button v-if="status.failed && !status.building && user?.admin" :disabled="busy==='index'" @click="send('index')">重试失败页</button>
          <small v-if="more && !status.building">索引已更新</small>
        </div>
      </template>
      <template v-if="result?.indexed && busy!=='search'">
        <p v-if="!result.matches.length" role="status">在已搜索的 {{result.indexed}} 本中未找到匹配页。试试包含更多画面的截图。</p>
        <div v-else class="matches" aria-label="匹配结果" role="list">
          <div v-for="match in result.matches" :key="match.id" class="match" role="listitem">
            <PageThumbnail nearby :page="match.page" :src="pagePreviewURL(match.id,match.page,'',true)" @select="read(match)"/>
            <div>
              <small v-if="cardSeries(match)">{{cardSeries(match)}}</small>
              <RouterLink :to="{path:'/book/'+match.id,query:origin}" title="查看卷册详情" @click="emit('dismiss')">
                {{match.title}}<ChevronRight :size="15" aria-hidden="true"/>
              </RouterLink>
              <button class="jump" @click="read(match)"><BookOpen :size="15"/>从此页阅读</button>
            </div>
          </div>
        </div>
      </template>
    </div>
  </section>
</template>

<style scoped>
section {background:var(--bg-elevated); border-bottom:1px solid var(--border-subtle)}
.image-search {padding:14px clamp(14px,2%,32px); font-size:14px}
.query,.tools,.match {display:flex; align-items:center; gap:12px}
.query img {width:64px; height:64px; background:var(--bg-input); border-radius:6px; object-fit:contain}
.close {margin-left:auto; align-self:flex-start; padding:7px; border-color:transparent; background:none; color:var(--text-secondary)}
.close:hover {background:var(--bg-hover); color:var(--text-primary)}
.tools {flex-wrap:wrap; gap:8px}
.tools button {padding:7px 10px}
.tools:empty {display:none}
p, .image-search>.tools:not(:empty), .matches {margin:14px 0 0}
small {font-size:13px; color:var(--text-secondary); font-variant-numeric:tabular-nums}
[role=alert] {color:var(--danger)}
.scope {overflow-wrap:anywhere; color:var(--text-secondary); font-size:13px}
.tools a {color:var(--accent-hover)}
.matches {display:grid; grid-template-columns:repeat(auto-fill,minmax(min(100%,280px),1fr)); column-gap:20px}
.match {padding:10px 0; border-top:1px solid var(--border-subtle); overflow-wrap:anywhere}
.match > button {display:block; flex:none; width:84px; padding:0; overflow:hidden; font-size:12px}
.match > button :deep(img),.match :deep(.waiting),.match :deep(.retry) {height:116px}
.match :deep(.page-number) {display:block; padding:3px}
.match a {display:block; font-weight:600; margin:3px 0 8px}
.match a svg {vertical-align:middle; color:var(--text-secondary)}
.match a:hover {color:var(--accent-hover)}
.jump {font-size:13px; padding:6px 9px; color:var(--accent-hover); background:var(--accent-soft); border-color:transparent}
</style>
