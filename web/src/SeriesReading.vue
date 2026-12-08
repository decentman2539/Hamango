<script setup lang="ts">
import {onMounted,ref} from 'vue'
import SeriesCoverButton from './SeriesCoverButton.vue'
import {user} from './session'
import {coverURL} from './library'

const props=defineProps<{library:string;series:string}>()
interface Reading { coverId:string; modified:string; bookId:string; page:number; total:number; completed:number }
const reading=ref<Reading>()
const failed=ref(false)
async function load() {
  failed.value=false
  try {
    const response=await fetch('/api/series/reading?'+new URLSearchParams(props))
    if(!response.ok) throw Error()
    reading.value=await response.json()
  } catch {failed.value=true}
}
onMounted(load)
</script>
<template>
  <section v-if="reading" class="series-reading" aria-label="系列阅读进度">
    <img :src="coverURL({id:reading.coverId,modified:reading.modified})" alt="系列封面">
    <div><p>已读 {{reading.completed}} / {{reading.total}} 卷</p>
      <RouterLink v-if="reading.bookId" class="primary" :to="'/book/'+reading.bookId+'/read'">{{reading.page ? '继续阅读' : '开始阅读'}}</RouterLink>
      <span v-else>全系列已读完</span>
      <SeriesCoverButton v-if="user?.admin" :library="Number(library)" :series="series" book-id="" @saved="load"/>
    </div>
  </section>
  <p v-if="failed" role="alert">无法加载系列进度 <button @click="load">重试</button></p>
</template>
<style scoped>
.series-reading {display:flex; align-items:center; gap:1.5rem; margin:1rem 0}
.series-reading img {width:clamp(96px,18vw,160px); aspect-ratio:2/3; object-fit:cover}
</style>
