<script setup lang="ts">
import {BookPlus} from '@lucide/vue'
import {defineAsyncComponent, onBeforeUnmount, ref} from 'vue'
import {marks, markKinds, setMark, type MarkKind} from './bookMarks'
import {setVolumeReadStatuses} from './readStatus'

const ReadListDialog = defineAsyncComponent(()=>import('./ReadListDialog.vue'))
const choosingList = ref(false)
const props = defineProps<{books: {id:string; pages:number}[]; selectAllLabel:string}>()
const selected = defineModel<string[]>({required:true})
const saving = defineModel<boolean>('saving', {required:true})
const emit = defineEmits<{changed:[]}>()
const notice = ref('')
let mounted = true
onBeforeUnmount(() => { mounted = false })
async function save(kind:MarkKind) {
  if (saving.value) return
  const ids = [...selected.value]
  saving.value = true
  notice.value = ''
  try {
    await setMark(kind,ids)
    if (mounted) {
      notice.value = '已加入' + marks[kind].title
      selected.value = []
    }
  } catch {
    if (mounted) notice.value = '无法加入' + marks[kind].title + '，请重试'
  } finally { if (mounted) saving.value = false }
}

async function mark(completed:boolean) {
  if (saving.value) return
  const ids = new Set(selected.value)
  const books = props.books.filter(book => ids.has(book.id))
  saving.value = true
  notice.value = ''
  const failed = await setVolumeReadStatuses(books, completed)
  if (!mounted) return
  selected.value = failed
  saving.value = false
  notice.value = failed.length
    ? `已保存 ${books.length-failed.length} 卷，剩余 ${failed.length} 卷可重试`
    : `已将 ${books.length} 卷标记为${completed?'已读':'未读'}`
  if (books.length > failed.length) emit('changed')
}
</script>
<template>
  <div v-if="selected.length" class="actions volume-actions">
    <span>已选择 {{selected.length}} 卷</span>
    <button v-if="selected.length < books.length" :disabled="saving"
      @click="selected=books.map(book => book.id)">{{selectAllLabel}}</button>
    <button :disabled="saving" @click="mark(true)">标记已读</button>
    <button :disabled="saving" @click="mark(false)">标记未读</button>
    <button v-for="kind in markKinds" :key="kind" :disabled="saving" @click="save(kind)">
      <component :is="marks[kind].icon" :size="16" aria-hidden="true"/>{{marks[kind].action}}
    </button>
    <button :disabled="saving" @click="choosingList=true"><BookPlus :size="16"/>加入书单</button>
    <ReadListDialog v-if="choosingList" :books="selected" @dismiss="choosingList=false" @joined="text=>{choosingList=false;selected=[];notice=text}"/>
    <button :disabled="saving" @click="selected=[]">取消选择</button>
  </div>
  <p v-if="notice" role="status">{{notice}}</p>
</template>
<style scoped>.volume-actions { flex-wrap:wrap; margin-block:12px }</style>
