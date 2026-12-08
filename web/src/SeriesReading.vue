<script setup lang="ts">
import {onBeforeUnmount,onMounted,ref} from 'vue'
import SeriesCoverButton from './SeriesCoverButton.vue'
import {user} from './session'
import {coverURL} from './library'
import {setSeriesReadStatus,waitForLibraryProgress} from './readStatus'

const props=defineProps<{library:string;series:string}>()
interface Reading { coverId:string; modified:string; bookId:string; page:number; total:number; completed:number }
const emit=defineEmits<{changed:[]}>()
const saving=ref(false), saveError=ref(false)
const reading=ref<Reading>()
const failed=ref(false)
let request: AbortController | undefined
async function load() {
  request?.abort()
  const controller = new AbortController()
  request = controller
  failed.value=false
  try {
    await waitForLibraryProgress()
    controller.signal.throwIfAborted()
    const response=await fetch('/api/series/reading?'+new URLSearchParams(props), {signal:controller.signal})
    if(!response.ok) throw Error()
    const result = await response.json()
    if (!controller.signal.aborted) reading.value=result
  } catch {
    if (!controller.signal.aborted) failed.value=true
  }
}
async function mark(completed:boolean) {
  saving.value=true
  saveError.value=false
  try {
    await setSeriesReadStatus(props.library, props.series, completed)
    reading.value = undefined
    emit('changed')
    await load()
  }catch{saveError.value=true}
  finally{saving.value=false}
}
defineExpose({refresh: load})
onBeforeUnmount(() => request?.abort())
onMounted(load)
</script>
<template>
  <section v-if="reading" class="series-reading" aria-label="系列阅读进度">
    <img :src="coverURL({id:reading.coverId,modified:reading.modified})" alt="系列封面">
    <div class="series-controls"><p>已读 {{reading.completed}} / {{reading.total}} 卷</p>
      <RouterLink v-if="reading.bookId" class="primary" :to="'/book/'+reading.bookId+'/read'">{{reading.page ? '继续阅读' : '开始阅读'}}</RouterLink>
      <span v-else>全系列已读完</span>
      <div class="actions">
        <button v-if="reading.completed<reading.total" :disabled="saving" @click="mark(true)">全系列标记已读</button>
        <button v-if="reading.completed || reading.page" :disabled="saving" @click="mark(false)">全系列标记未读</button>
      </div>
      <p v-if="saveError" role="alert">系列进度保存失败，请重试</p>
      <SeriesCoverButton v-if="user?.admin" :library="Number(library)" :series="series" book-id="" @saved="load"/>
    </div>
  </section>
  <p v-if="failed" role="alert">无法加载系列进度 <button @click="load">重试</button></p>
</template>
<style scoped>
.series-reading {display:flex; align-items:center; gap:1.5rem; margin:1rem 0}
.series-reading img {width:clamp(96px,18vw,160px); aspect-ratio:2/3; object-fit:cover}
.series-controls {display:grid; justify-items:start; gap:10px; min-width:0}
.series-controls p {margin:0}
</style>
