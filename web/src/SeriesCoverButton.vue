<script setup lang="ts">
import {Images, RotateCcw} from '@lucide/vue'
import CoverCandidateList from './CoverCandidateList.vue'
import {computed,ref} from 'vue'
import {refreshSeriesCover} from './library'
const props=defineProps<{library:number;series:string;bookId:string}>()
const busy=ref(false), status=ref('')
const managing = ref(false)
const candidates = ref<{id:number; selected:boolean}[]>([])
const params = computed(() => new URLSearchParams({library:String(props.library), series:props.series}).toString())
const candidateURL = (id?:number) => `/api/series/cover-candidates${id ? '/'+id : ''}?${params.value}`
async function loadCandidates() {
  const response = await fetch(candidateURL())
  if (!response.ok) throw Error()
  candidates.value = await response.json()
}
async function toggleCandidates() {
  managing.value = !managing.value
  if (!managing.value) return
  try { await loadCandidates() } catch { status.value = '无法读取系列封面' }
}
async function changeCandidate(id:number, method:'PUT'|'DELETE') {
  busy.value=true
  status.value=''
  try {
    if (!(await fetch(candidateURL(id),{method})).ok) throw Error()
    refreshSeriesCover()
    await loadCandidates()
    status.value='系列封面已更新'
  } catch { status.value='系列封面保存失败，请重试' }
  finally { busy.value=false }
}
function upload(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (file) void apply(file)
}
async function apply(file?: File) {
  status.value=''
  busy.value=true
  try {
    const response=await fetch('/api/series/cover?'+params.value,{
      method:file ? 'POST' : 'PUT',
      headers:{'Content-Type':file ? 'application/octet-stream' : 'application/json'},
      body:file ?? JSON.stringify({bookId:props.bookId})
    })
    if (!response.ok) {
      status.value = response.status < 500 ? (await response.text()).trim() : '系列封面保存失败，请重试'
      return
    }
    refreshSeriesCover()
    if (managing.value) await loadCandidates()
    status.value='系列封面已更新'
  } catch { status.value='系列封面保存失败，请重试' }
  finally {busy.value=false}
}
</script>
<template>
  <div :class="{'cover-options':!bookId}">
    <button type="button" :disabled="busy" @click="apply()"><RotateCcw v-if="!bookId" :size="16" aria-hidden="true"/>{{bookId?'用此卷作系列封面':'恢复首卷封面'}}</button>
    <template v-if="!bookId">
      <label>上传系列封面 <input type="file" accept="image/jpeg,image/png,image/webp,image/gif" :disabled="busy" @change="upload"></label>
      <button type="button" :aria-expanded="managing" @click="toggleCandidates"><Images :size="16" aria-hidden="true"/>管理系列封面</button>
      <CoverCandidateList v-if="managing" :candidates="candidates" :busy="busy" :image-url="candidateURL"
        image-label="上传系列封面" @change="changeCandidate"/>
    </template>
    <span role="status">{{status}}</span>
  </div>
</template>
<style scoped>
.cover-options { display:flex; align-items:center; flex-wrap:wrap; gap:8px; margin-top:8px; }
.cover-options label { min-width:0; flex-basis:100%; display:flex; align-items:center; flex-wrap:wrap; gap:6px; font-size:14px; }
.cover-options input { min-width:0; max-width:100%; flex:1 1 180px; }
.cover-options button { gap:6px; }
.cover-options [role="status"]:empty { display:none; }
</style>
