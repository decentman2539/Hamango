<script setup lang="ts">
import {onMounted, ref} from 'vue'

import {setReadStatus,waitForProgress} from './readStatus'

const props = defineProps<{id:string; pages:number}>()
const page = ref<number>()
const busy = ref(false)
const error = ref('')
const endpoint = '/api/books/' + props.id + '/progress'

async function load() {
  busy.value = true
  error.value = ''
  try {
    await waitForProgress(props.id)
    const response = await fetch(endpoint + '?recorded=true')
    if (!response.ok) throw Error()
    page.value = await response.json()
  } catch {
    error.value = '无法读取阅读状态'
  } finally {
    busy.value = false
  }
}

async function mark(completed:boolean) {
  busy.value = true
  error.value = ''
  try {
    await setReadStatus(props.id, props.pages, completed)
    page.value = completed ? props.pages : 0
  } catch {
    error.value = '无法保存阅读状态'
  } finally {
    busy.value = false
  }
}
onMounted(load)
</script>

<template>
  <slot :in-progress="page !== undefined && page > 0 && page < pages"/>
  <div class="actions" v-if="page!==undefined">
    <span>{{page===0?'未读':page>=pages?'已读':'已读至第 '+page+' 页'}}</span>
    <button v-if="page<pages" :disabled="busy" @click="mark(true)">标记已读</button>
    <button v-if="page>0" :disabled="busy" @click="mark(false)">标记未读</button>
  </div>
  <p v-if="error" role="alert">{{error}} <button @click="load">重新加载</button></p>
</template>
