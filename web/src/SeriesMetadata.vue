<script setup lang="ts">
import {computed, onMounted, ref} from 'vue'
import {user} from './session'

const props = defineProps<{library:string;series:string}>()
const endpoint = computed(() => '/api/series/metadata?' + new URLSearchParams(props))
interface Metadata {summary:string;publisher:string;language:string;status:string}
const statuses:Record<string,string> = {ONGOING:'连载中',ENDED:'已完结',HIATUS:'休刊中',ABANDONED:'已中止'}
const stored = ref<Metadata>()
const draft = ref<Metadata>()
const error = ref('')
const busy = ref(false)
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
  const submitted = JSON.stringify(draft.value)
  busy.value = true
  error.value = ''
  try {
    const response = await fetch(endpoint.value, {method:'PUT',headers:{'Content-Type':'application/json'},body:submitted})
    if (!response.ok) throw Error()
    stored.value = await response.json()
    if (JSON.stringify(draft.value) === submitted) draft.value = undefined
  } catch { error.value = '无法保存系列资料' }
  finally { busy.value = false }
}
onMounted(load)
</script>
<template>
<section class="metadata">
  <form v-if="draft" @submit.prevent="save">
    <label>简介<textarea v-model="draft.summary" rows="4"></textarea></label>
    <label>出版社<input v-model.trim="draft.publisher"></label>
    <label>语言<input v-model.trim="draft.language"></label>
    <label>出版状态<select v-model="draft.status"><option value="">未指定</option><option v-for="(label,key) in statuses" :key="key" :value="key">{{label}}</option></select></label>
    <button :disabled="busy">保存系列资料</button> <button type="button" :disabled="busy" @click="draft=undefined;error=''">取消</button>
  </form>
  <template v-else-if="stored">
    <p v-if="stored.summary" class="series-summary">{{stored.summary}}</p>
    <dl><template v-if="stored.publisher"><dt>出版社</dt><dd>{{stored.publisher}}</dd></template>
    <template v-if="stored.language"><dt>语言</dt><dd>{{stored.language}}</dd></template>
    <template v-if="stored.status"><dt>出版状态</dt><dd>{{statuses[stored.status]}}</dd></template></dl>
    <button v-if="user?.admin" @click="draft={...stored}">编辑系列资料</button>
  </template>
  <p v-if="error" role="alert">{{error}} <button v-if="!stored" @click="load">重试</button></p>
</section>
</template>

<style scoped>
.series-summary {
  white-space: pre-line;
  overflow-wrap: anywhere;
}
</style>
