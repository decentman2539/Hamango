<script setup lang="ts">
import {computed, nextTick, ref} from 'vue'
import {creatorFields,message,type Book,type VolumeMetadata} from './library'
import {user} from './session'
import {updateBookMetadata} from './bookEdits'

const emit=defineEmits<{saved:[]}>()
const props=defineProps<{book:Book}>()
type Field=keyof VolumeMetadata
function defaultValue(key: Field) {
  return props.book.imported?.[key] ?? props.book.archiveMetadata[key]
}
const fields: {key:Field;label:string}[]=[
  {key:'number',label:'卷号'},
  {key:'writer',label:'作者'}, ...creatorFields, {key:'releaseDate',label:'发行日期'}, {key:'summary',label:'简介'}
]
const keys: Field[] = ['title', ...fields.map(field => field.key)]
const filename = computed(() => props.book.source.split('/').pop()!.replace(/\.[^.]+$/, ''))
const sourceTitle = computed(() => defaultValue('title') || filename.value)
function source(key: Field) {
  if (props.book.imported?.[key] != null) return '导入'
  return key === 'title' && sourceTitle.value === filename.value ? '与文件名相同' : '归档'
}
const editing=ref(false)
defineExpose({editing})
const editorButton = ref<HTMLButtonElement>()
const form = ref<HTMLFormElement>()
const saving=ref(false)
const draft=ref<Partial<VolumeMetadata>>({})

let original: Partial<VolumeMetadata> = {}
async function openEditor(){
  original = {...props.book.edits}
  draft.value={...props.book.edits}
  editing.value=true
  await nextTick()
  form.value?.querySelector<HTMLInputElement>('input')?.focus()
}
async function closeEditor() {
  editing.value = false
  await nextTick()
  editorButton.value?.focus()
}
function toggle(key:Field, event:Event){
  if((event.target as HTMLInputElement).checked) draft.value[key]=props.book[key] ?? ''
  else delete draft.value[key]
}
async function save(){
  if (saving.value) return
  const submitted = {...draft.value}
  saving.value=true
  try{
    const changes: Partial<Record<Field, string | null>> = {}
    for (const key of keys) {
      if (submitted[key] !== original[key]) changes[key] = submitted[key] ?? null
    }
    await updateBookMetadata(props.book.id, changes)
    original = submitted
    if (!keys.some(key => draft.value[key] !== submitted[key])) await closeEditor()
    emit('saved')
  } catch(e){message.value=e instanceof Error?e.message:'无法保存元数据'}
  finally{saving.value=false}
}
</script>

<template>
<section class="metadata">
  <button v-if="user?.admin && !editing" ref="editorButton" @click="openEditor">编辑元数据</button>
  <form v-if="editing" ref="form" class="metadata-form" @submit.prevent="save">
    <div>
      <div class="title-label">
        <label for="comic-title">漫画名</label>
        <button v-if="draft.title !== undefined" type="button" @click="delete draft.title">恢复原名</button>
      </div>
      <input id="comic-title" type="text" :value="draft.title ?? (sourceTitle === filename ? '' : sourceTitle)"
        :placeholder="filename" @input="draft.title=($event.target as HTMLInputElement).value">
      <small>{{ draft.title !== undefined ? '手工设置' : source('title') }} · 留空显示文件名：{{filename}}</small>
    </div>
    <div v-for="field in fields" :key="field.key">
      <label><input type="checkbox" :checked="field.key in draft" @change="toggle(field.key,$event)"> 手工设置{{field.label}}</label>
      <template v-if="field.key in draft">
        <textarea v-if="field.key==='summary'" :aria-label="field.label" v-model="draft[field.key]" rows="4"/>
        <input v-else :type="field.key==='releaseDate' ? 'date' : 'text'" :aria-label="field.label" v-model="draft[field.key]">
      </template>
      <small v-else-if="defaultValue(field.key)">{{source(field.key)}}：{{defaultValue(field.key)}}</small>
    </div>
    <div class="actions"><button :disabled="saving">保存元数据</button><button type="button" :disabled="saving" @click="closeEditor">取消</button></div>
  </form>
</section>
</template>

<style scoped>
.metadata-form{display:grid;gap:14px;max-width:480px}.metadata-form label,.metadata-form small{display:block;margin-bottom:6px}.metadata-form input[type=checkbox]{width:auto}.metadata-form input:not([type=checkbox]),.metadata-form textarea{width:100%}
.title-label {display:flex;justify-content:space-between;align-items:center;min-height:32px}
.title-label button {padding:2px 6px;font-size:13px;color:var(--accent);background:none;border:0}
.metadata-form small {overflow-wrap:anywhere;color:var(--text-secondary);margin-top:4px}
</style>
