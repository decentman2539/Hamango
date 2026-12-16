<script setup lang="ts">
import {computed, nextTick, ref, watch} from 'vue'
import {useRoute, useRouter} from 'vue-router'
import {Search} from '@lucide/vue'
import LoadingIndicator from './LoadingIndicator.vue'
import CatalogPagination from './CatalogPagination.vue'
import ShelfMode from './ShelfMode.vue'
import ReadBadge from './ReadBadge.vue'
import {isSaving, marks, setMark, waitForMarks, type MarkKind} from './bookMarks'
import {cardSeries, cardSubtitles, completedScan, coverURL} from './library'
import {waitForLibraryWrites} from './bookEdits'
import {vNearbyCover} from './nearbyCover'
import {routePage} from './pagination'
import type {ShelfCard} from './shelfPages'
import {rememberKeyboardLink, restoreKeyboardLink, restoreShelfScroll} from './shelfScroll'
import {user} from './session'

const props = defineProps<{kind:MarkKind}>()
const route = useRoute(), router = useRouter()
const mark = computed(() => marks[props.kind])
const page = computed(() => routePage(route.query.page))
const query = computed(() => typeof route.query.q === 'string' ? route.query.q : '')
const search = ref(query.value)
const grid = ref<HTMLElement>()
const result = ref<{items:ShelfCard[], total:number}>()
const pages = computed(() => Math.ceil((result.value?.total ?? 0)/24))
const subtitles = computed(() => cardSubtitles(result.value?.items ?? [],cardSeries))
const failed = ref(false), saveError = ref(''), revision = ref(0)
watch(search, (value,_,cleanup) => {
  if (value.trim() === query.value) return
  const timer = window.setTimeout(() => router.replace({query:{q:value.trim() || undefined}}),200)
  cleanup(() => clearTimeout(timer))
})
watch([() => props.kind, () => user.value?.id, query, page, completedScan, revision],
  async ([kind,account,q,at], old, cleanup) => {
    const controller = new AbortController(), signal = controller.signal
    cleanup(() => controller.abort())
    if (kind !== old[0] || q !== old[2]) search.value = q
    if (kind !== old[0] || account !== old[1] || q !== old[2] || at !== old[3]) result.value = undefined
    failed.value = false
    saveError.value = ''
    try {
      await Promise.all([waitForMarks(kind),waitForLibraryWrites()])
      signal.throwIfAborted()
      const response = await fetch('/api/me/marks/'+kind+'?'+new URLSearchParams({q,page:String(at)}),{signal})
      if (!response.ok) throw Error()
      const data = await response.json()
      if (signal.aborted) return
      const last = Math.max(1,Math.ceil(data.total/24))
      if (at > last) {
        await router.replace({query:{...route.query,page:last>1 ? String(last) : undefined}})
        return
      }
      result.value = data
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

async function remove(id:string) {
  const kind = props.kind
  saveError.value = ''
  try {
    await setMark(kind,id,false)
    if (kind===props.kind) revision.value++
  } catch {
    if (kind===props.kind) saveError.value = '无法'+marks[kind].remove+'，请重试'
  }
}
</script>
<template>
  <div class="wrap" :class="{'shelf-ready':!!result}">
    <div class="row personal-heading">
      <div class="heading"><h1>{{mark.title}}</h1><span v-if="result" class="shelf-count">{{result.total}} 本</span></div>
      <ShelfMode v-if="kind==='favorite'" volumes to="/favorites/series"/>
      <label><Search :size="16" aria-hidden="true"/><input v-model="search" type="search" placeholder="搜索书名" :aria-label="'搜索'+mark.title"></label>
    </div>
    <p v-if="saveError" role="alert">{{saveError}}</p>
    <p v-if="failed" role="alert">无法加载{{mark.title}} <button @click="revision++">重试</button></p>
    <LoadingIndicator v-else-if="!result" :label="'正在加载'+mark.title"/>
    <p v-else-if="!result.total" class="empty-state">{{query?'没有匹配的漫画':kind==='favorite'?'暂无收藏':'暂无稍后阅读的漫画'}}</p>
    <template v-else>
      <CatalogPagination top :page="page" :pages="pages" :label="mark.title+'分页'"/>
      <div ref="grid" class="grid">
        <div v-for="book in result.items" :key="book.id" class="marked-book">
          <RouterLink class="card" :to="{path:'/book/'+book.id,query:{shelf:route.fullPath}}" @click.capture="rememberKeyboardLink">
            <div class="card-cover"><img v-nearby-cover="coverURL(book)" alt=""><ReadBadge v-if="book.completed"/></div>
            <strong class="card-title" :title="book.title">{{book.title}}</strong>
            <small><template v-if="subtitles.get(book)">{{subtitles.get(book)}} · </template>{{book.pages}} 页</small>
          </RouterLink>
          <button :class="kind" :disabled="isSaving(kind,book.id)" :aria-label="mark.remove+' '+book.title"
            :title="mark.remove" @click="remove(book.id)">
            <component :is="mark.icon" :size="17" fill="currentColor" aria-hidden="true"/>
          </button>
        </div>
      </div>
      <CatalogPagination :page="page" :pages="pages" :label="mark.title+'分页'"/>
    </template>
  </div>
</template>
<style scoped>
.personal-heading {flex-wrap:wrap;gap:10px}
h1 {margin:0}
.heading {display:flex;align-items:baseline;gap:10px}
.shelf-count {font-size:14px;color:var(--text-muted)}
label {display:flex;align-items:center;position:relative;margin:0;max-width:100%;color:var(--text-muted)}
label svg {position:absolute;left:10px;pointer-events:none}
input {padding-left:32px;width:clamp(140px,22vw,260px);min-width:0}
.marked-book {position:relative;min-width:0;display:grid}
.marked-book button {position:absolute;top:12px;left:12px;width:34px;height:34px;padding:0;display:grid;place-items:center;color:var(--accent);background:#10131ddd;border:1px solid #ffffff26;border-radius:50%}
.marked-book button.favorite {color:#ff8999}
.marked-book button:hover {background:#292d37}
</style>
