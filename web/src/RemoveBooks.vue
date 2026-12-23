<script setup lang="ts">
import {computed, onBeforeUnmount, ref, watch} from 'vue'
import {Trash2} from '@lucide/vue'
import {useRoute} from 'vue-router'
import ConfirmButton from './ConfirmButton.vue'
import type {FolderRef} from './CollectionData'
import {message} from './library'
import {user} from './session'
import {previewRemoval, removeBooks} from './bookEdits'

const props = defineProps<{
  books?:{id:string}[]
  series?:FolderRef[]
  label:string
  disabled?:boolean
  iconOnly?:boolean
}>()
const emit = defineEmits<{removed:[count:number]; confirming:[open:boolean]; saving:[busy:boolean]}>()
const route = useRoute()
const armed = ref(false)
const busy = ref(false)
const preview = ref<{count:number; revision?:string}>()
const selection = computed(()=>({
  books:props.books?.map(b=>b.id) ?? [],
  series:props.series?.map(({libraryId,series})=>({libraryId,series})) ?? []
}))
const pending = computed(()=>armed.value && !preview.value)
const confirmText = computed(()=>{
  if (!preview.value) return '核对中…'
  if (!selection.value.series.length) return '确认删除'
  return '确认删除\n'+preview.value.count+' 卷'
})

// Never transfer confirmation to a different selection after a refresh.
watch(()=>JSON.stringify([route.fullPath,user.value?.id,selection.value]),()=>{armed.value=false})
watch(armed, async (open,_,cleanup)=>{
  emit('confirming',open)
  preview.value = undefined
  if (!open) return
  message.value = ''
  const targets = selection.value
  if (!targets.series.length && targets.books.length===1) {
    preview.value = {count:1}
    return
  }
  const request = new AbortController()
  cleanup(()=>request.abort())
  try {
    const data = await previewRemoval(targets,request.signal)
    if (!request.signal.aborted) preview.value = data
  } catch (cause) {
    if (request.signal.aborted) return
    armed.value = false
    message.value = cause instanceof Error ? cause.message : '无法核对漫画，请重试'
  }
})
let mounted = true
onBeforeUnmount(()=>{
  mounted=false
  if (armed.value) emit('confirming',false)
})
async function confirm() {
  if (busy.value || !preview.value) return
  const {count,revision} = preview.value
  const owner = user.value, path = route.fullPath
  busy.value = true
  emit('saving',true)
  try {
    await removeBooks(selection.value,revision)
    if (owner !== user.value) return
    message.value = '已从书库移出 '+count+' 卷'
    if (mounted && path===route.fullPath) emit('removed',count)
  } catch (cause) {
    if (owner===user.value) message.value = cause instanceof Error ? cause.message : '删除失败，请重试'
  } finally {
    busy.value = false
    if (mounted) emit('saving',false)
  }
}
</script>

<template>
  <ConfirmButton v-if="user?.admin" v-model:armed="armed" class="remove-books"
    :disabled="busy || disabled" :pending="pending" :confirm="confirmText" @confirm="confirm"
    :aria-label="armed ? confirmText.replace('\n',' ') : label" :title="armed ? confirmText : label" aria-live="polite">
    <Trash2 :size="17" aria-hidden="true"/><span v-if="!iconOnly">{{busy?'删除中…':'删除'}}</span>
  </ConfirmButton>
</template>

<style scoped>
button.remove-books {color:var(--error)}
button.remove-books:not(.armed):hover:not(:disabled) {background:color-mix(in srgb,var(--error) 12%,var(--bg-surface));color:var(--error)}
button.remove-books.armed,button.remove-books.armed:hover:not(:disabled) {
  color:white;background:#c73042;border-color:transparent;white-space:nowrap;
  font-size:14px;line-height:1.3;padding-inline:10px;flex:none;
}
button.remove-books.armed:hover:not(:disabled) {background:#ab2535}
</style>
