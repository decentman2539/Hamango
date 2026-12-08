<script setup lang="ts">
import {onBeforeUnmount, ref} from 'vue'
import AddToReadList from './AddToReadList.vue'
import {setReadStatus} from './readStatus'
import {user} from './session'

const props = defineProps<{books: {id:string; pages:number}[]; selectAllLabel:string}>()
const selected = defineModel<string[]>({required:true})
const saving = defineModel<boolean>('saving', {required:true})
const emit = defineEmits<{changed:[]}>()
const notice = ref('')
let mounted = true
onBeforeUnmount(() => { mounted = false })

async function mark(completed:boolean) {
  if (saving.value) return
  const ids = new Set(selected.value)
  const books = props.books.filter(book => ids.has(book.id))
  const failed:string[] = []
  saving.value = true
  notice.value = ''
  for (const book of books) {
    try { await setReadStatus(book.id, book.pages, completed) }
    catch { failed.push(book.id) }
  }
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
    <AddToReadList v-if="user?.admin" :books="selected" :disabled="saving" @saved="notice=$event;selected=[]"/>
    <button :disabled="saving" @click="selected=[]">取消选择</button>
  </div>
  <p v-if="notice" role="status">{{notice}}</p>
</template>
<style scoped>.volume-actions { flex-wrap:wrap; margin-block:12px }</style>
