<script setup lang="ts">
import {computed, onBeforeUnmount, onMounted, ref} from 'vue'
import {RotateCcw} from '@lucide/vue'
import AdminDialog from './AdminDialog.vue'
import LoadingIndicator from './LoadingIndicator.vue'
import {completedScan, refreshSeriesCover, type LibrarySource} from './library'

const props = defineProps<{library:LibrarySource}>()
defineEmits<{dismiss:[]}>()
const books = ref<{id:string; source:string}[]>()
const busy = ref('')
const error = ref('')
const limit = ref(50)
const query = ref('')
const filtered = computed(()=>{
  const text = query.value.toLowerCase().trim()
  return books.value?.filter(book=>book.source.toLowerCase().includes(text)) ?? []
})
const request = new AbortController()
async function load() {
  error.value = ''
  try {
    const response = await fetch('/api/libraries/'+props.library.id+'/removed',{signal:request.signal})
    if (!response.ok) throw Error()
    books.value = await response.json()
  } catch {error.value='无法加载已移出的漫画'}
}
async function restore(id:string) {
  if (busy.value) return
  busy.value = id
  error.value = ''
  try {
    const response = await fetch('/api/books/'+encodeURIComponent(id)+'/restore',{method:'POST'})
    if (response.status===409) {
      error.value='无法恢复，请检查原文件是否存在且可读取'
      return
    }
    if (response.status===404) {
      await load()
      return
    }
    if (!response.ok) throw Error()
    books.value = books.value?.filter(book=>book.id!==id)
    refreshSeriesCover()
    completedScan.value++
  } catch {error.value='无法恢复漫画，请重试'}
  finally {busy.value=''}
}
onMounted(load)
onBeforeUnmount(()=>request.abort())
</script>

<template>
  <AdminDialog :title="'已移出 · '+library.name" :busy="!!busy" @dismiss="$emit('dismiss')">
    <div class="removed">
      <template v-if="books?.length">
        <input v-if="books.length>8 || query" type="search" v-model="query" placeholder="搜索文件名或目录" aria-label="搜索文件名或目录" @input="limit=50">
        <ul>
          <li v-for="book in filtered.slice(0,limit)" :key="book.id">
            <span>{{book.source}}</span>
            <button :disabled="!!busy" @click="restore(book.id)"><RotateCcw :size="15" aria-hidden="true"/>{{busy===book.id?'恢复中…':'恢复'}}</button>
          </li>
        </ul>
        <button v-if="limit<filtered.length" @click="limit+=50">加载更多</button>
        <p v-if="!filtered.length">没有匹配的漫画</p>
      </template>
      <p v-else-if="books">暂无已移出的漫画</p>
      <LoadingIndicator v-else-if="!error" inline label="正在加载"/>
      <p v-if="error" role="alert">{{error}} <button v-if="!books" @click="load">重试</button></p>
    </div>
  </AdminDialog>
</template>

<style scoped>
.removed {display:grid;gap:10px;padding:14px 18px;font-size:14px}
ul {padding:0;margin:0;list-style:none;overflow:auto;max-height:55dvh}
li {display:flex;align-items:center;justify-content:space-between;gap:12px;padding-block:8px}
li+li {border-top:1px solid var(--border-subtle)}
li button {flex:none;padding:6px 10px}
p {margin:0}
[role=alert] {color:var(--error)}
</style>
