<script setup lang="ts">
import {ChevronLeft as PageBack, ChevronRight as PageNext} from '@lucide/vue'
import {computed, nextTick, ref, watch} from 'vue'
import {completedScan, libraries} from './library'
import {useRoute, useRouter} from 'vue-router'
import {routePage} from './pagination'
import {restoreShelfScroll} from './shelfScroll'
import {user} from './session'

interface DuplicateBook { id: string; title: string; libraryId: number; source: string }
const groups = ref<DuplicateBook[][]>([])
const state = ref<'loading' | 'ready' | 'error'>('loading')
const retry = ref(0)
const route = useRoute(), router = useRouter()
const page = computed(() => routePage(route.query.page))
const pages = ref(1)
const keys = ref<string[]>([])
const sizes = ref<number[]>([])
const groupID = computed(() => typeof route.query.group === 'string' ? route.query.group : '')
watch([completedScan, retry, () => user.value?.admin, page, groupID], async ([,, admin, requested, group], _, cleanup) => {
  if (!admin) return
  const controller = new AbortController()
  cleanup(() => controller.abort())
  state.value = 'loading'
  try {
    const query = new URLSearchParams({page: String(requested), group})
    const response = await fetch('/api/duplicates?' + query, {signal: controller.signal})
    if (!response.ok) throw Error()
    const result = await response.json()
    if (controller.signal.aborted) return
    pages.value = result.pages
    if (requested > result.pages) {
      await router.replace({query: {...route.query, page: result.pages > 1 ? String(result.pages) : undefined}})
      return
    }
    groups.value = result.groups
    sizes.value = result.sizes
    keys.value = result.keys
    state.value = 'ready'
    await nextTick()
    if (!controller.signal.aborted) restoreShelfScroll(route.fullPath)
  } catch {
    if (!controller.signal.aborted) state.value = 'error'
  }
}, {immediate: true})
</script>

<template>
  <div class="wrap" :class="{'shelf-ready': state === 'ready'}">
    <RouterLink v-if="groupID" :to="{query: {page: route.query.overview}}">← 重复卷册</RouterLink>
    <RouterLink v-else to="/manage/libraries">← 管理书库</RouterLink>
    <h1>重复卷册</h1>
    <p v-if="!user?.admin">需要管理员权限</p>
    <p v-else-if="state === 'loading'" role="status">正在查找重复卷册…</p>
    <p v-else-if="state === 'error'" role="alert">无法读取重复卷册 <button @click="retry++">重试</button></p>
    <p v-else-if="!groups.length">{{ groupID ? '此组已无重复卷册' : '没有重复卷册' }}</p>
    <ol v-else class="duplicate-groups">
      <li v-for="(group, index) in groups" :key="group[0].id">
        <ul>
          <li v-for="book in group" :key="book.id">
            <RouterLink :to="{path: '/book/' + book.id, query: {duplicates: route.fullPath}}">{{ book.title }}</RouterLink>
            <small>{{ libraries.find(library => library.id === book.libraryId)?.name }} / {{ book.source }}</small>
          </li>
        </ul>
        <RouterLink v-if="!groupID && sizes[index] > group.length" :to="{query: {group: keys[index], overview: route.query.page}}">查看全部 {{ sizes[index] }} 份</RouterLink>
      </li>
    </ol>
    <nav v-if="state === 'ready' && pages > 1" aria-label="重复卷册分页">
      <RouterLink v-if="page > 1" :to="{query: {...route.query, page: page > 2 ? String(page - 1) : undefined}}" aria-label="上一页" title="上一页" data-page-step><PageBack :size="19" aria-hidden="true"/></RouterLink>
      <span>第 {{ page }} / {{ pages }} 页</span>
      <RouterLink v-if="page < pages" :to="{query: {...route.query, page: String(page + 1)}}" aria-label="下一页" title="下一页" data-page-step><PageNext :size="19" aria-hidden="true"/></RouterLink>
    </nav>
  </div>
</template>

<style scoped>
.duplicate-groups, .duplicate-groups ul { list-style: none; padding: 0; }
.duplicate-groups > li { border-top: 1px solid currentColor; padding: 12px 0; }
.duplicate-groups ul { display: grid; gap: 8px; overflow-wrap: anywhere; }
nav { display: flex; gap: 16px; flex-wrap: wrap; }
.duplicate-groups small { display: block; }
</style>
