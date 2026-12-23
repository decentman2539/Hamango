<script setup lang="ts">
import {computed,onBeforeUnmount,onMounted,ref} from 'vue'
import {BookOpen, CheckCheck, Ellipsis, Undo2} from '@lucide/vue'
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
    if (!controller.signal.aborted) {
      reading.value=undefined
      failed.value=true
    }
  }
}
async function mark(completed:boolean) {
  closeMenu()
  saving.value=true
  saveError.value=false
  try {
    await setSeriesReadStatus(props.library, props.series, completed)
    emit('changed')
    await load()
  }catch{saveError.value=true}
  finally{saving.value=false}
}
const menu = ref<HTMLButtonElement>()
const expanded = ref(false)
function closeMenu() {
  if (!expanded.value) return
  expanded.value=false
  menu.value?.focus()
}
function onBlur(event:FocusEvent) {
  if (!(event.currentTarget as HTMLElement).contains(event.relatedTarget as Node)) expanded.value=false
}
defineExpose({refresh:load, total:computed(()=>reading.value?.total)})
onBeforeUnmount(() => request?.abort())
onMounted(load)
</script>
<template>
  <section v-if="reading" class="series-reading" aria-label="系列阅读进度">
    <p>已读 {{reading.completed}} / {{reading.total}} 卷</p>
    <div class="series-controls">
      <RouterLink v-if="reading.bookId" class="primary" :to="'/book/'+reading.bookId+'/read'">
        <BookOpen :size="17" aria-hidden="true"/>{{reading.page ? '继续阅读' : '开始阅读'}}
      </RouterLink>
      <span v-else>全系列已读完</span>
      <div class="mark-menu" @keydown.esc="closeMenu" @focusout="onBlur">
        <button class="more" ref="menu" aria-label="系列阅读操作" title="系列阅读操作" :aria-expanded="expanded" @click="expanded=!expanded"><Ellipsis :size="18" aria-hidden="true"/></button>
        <div class="marks" :class="{expanded}">
          <button v-if="reading.completed<reading.total" :disabled="saving" @click="mark(true)"><CheckCheck :size="16" aria-hidden="true"/>全系列标记已读</button>
          <button v-if="reading.completed || reading.page" :disabled="saving" @click="mark(false)"><Undo2 :size="16" aria-hidden="true"/>全系列标记未读</button>
        </div>
      </div>
    </div>
    <p v-if="saveError" role="alert">系列进度保存失败，请重试</p>
  </section>
  <div v-else-if="!failed" class="series-reading pending" aria-hidden="true">
    <p></p><span></span>
  </div>
  <p v-if="failed" role="alert">无法加载系列进度 <button @click="load">重试</button></p>
</template>
<style scoped>
.series-reading { display:grid; gap:10px; flex:1 1 172px; container-type:inline-size; }
.series-reading p { margin:0; color:var(--text-secondary); font-size:14px; }
.pending p, .pending span { background:var(--bg-elevated); border-radius:var(--radius-sm); }
.pending p { width:92px; height:1lh; }
.pending span { width:112px; height:calc(1lh + 18px); }
.series-controls,.marks { display:flex; align-items:center; flex-wrap:wrap; gap:8px; }
.series-controls :is(button,a) { gap:6px; }
.more { display:none; }
@container (max-width:480px) {
  .more { display:inline-flex; padding-inline:10px; }
  .mark-menu { position:relative; }
  .marks:not(.expanded) { display:none; }
  .marks { position:absolute; top:calc(100% + 4px); right:0; width:max-content; z-index:4; padding:6px; flex-direction:column; background:var(--bg-surface); box-shadow:var(--shadow-lg); border:1px solid var(--border-strong); border-radius:var(--radius-md); }
}
</style>
