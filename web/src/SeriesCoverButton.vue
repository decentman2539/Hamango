<script setup lang="ts">
import {useDismissOutside} from './dismissOutside'
import {Images, RotateCcw, Upload} from '@lucide/vue'
import CoverCandidateList from './CoverCandidateList.vue'
import {computed,ref} from 'vue'
import {refreshSeriesCover} from './library'
const props=defineProps<{library:string;series:string;bookId:string}>()
const busy=ref(false), status=ref('')
const fileInput = ref<HTMLInputElement>()
const managing = ref(false)
const region = ref<HTMLElement>()
useDismissOutside(() => managing.value, () => [region.value], () => managing.value = false)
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
  <div ref="region" :class="{'cover-options':!bookId}">
    <button v-if="bookId" type="button" :disabled="busy" @click="apply()"><Images :size="16"/>用此卷作系列封面</button>
    <template v-if="!bookId">
      <input ref="fileInput" hidden aria-label="上传系列封面" type="file" accept="image/jpeg,image/png,image/webp,image/gif" :disabled="busy" @change="upload">
      <button type="button" aria-label="上传系列封面" title="上传系列封面" :disabled="busy" @click="fileInput?.click()"><Upload :size="17"/>上传</button>
      <button type="button" aria-label="管理系列封面" title="管理系列封面" :aria-expanded="managing" @click="toggleCandidates"><Images :size="17"/>管理</button>
      <button type="button" aria-label="恢复首卷封面" title="恢复首卷封面" :disabled="busy" @click="apply()"><RotateCcw :size="17"/>恢复</button>
      <CoverCandidateList v-if="managing" :candidates="candidates" :busy="busy" :image-url="candidateURL"
        image-label="上传系列封面" @change="changeCandidate"/>
    </template>
    <span role="status">{{status}}</span>
  </div>
</template>
<style scoped>
.cover-options { display:flex; align-items:center; flex-wrap:wrap; gap:8px; margin-top:8px; }
.cover-options button { gap:5px; padding:8px 10px; }
@media (max-width:520px) { .cover-options button {padding-inline:7px;font-size:13px} }
.cover-options [role="status"]:empty { display:none; }
</style>
