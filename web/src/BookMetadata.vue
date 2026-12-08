<script setup lang="ts">
import {ref} from 'vue'
import {books,message,type Book,type VolumeMetadata} from './library'
import {user} from './session'

const props=defineProps<{book:Book}>()
type Field=keyof VolumeMetadata
const fields: {key:Field;label:string}[]=[
  {key:'title',label:'书名'}, {key:'number',label:'卷号'},
  {key:'writer',label:'作者'}, {key:'summary',label:'简介'}
]
const editing=ref(false)
const saving=ref(false)
const draft=ref<Partial<VolumeMetadata>>({})

function openEditor(){
  draft.value={...props.book.edits}
  editing.value=true
}
function toggle(key:Field, event:Event){
  if((event.target as HTMLInputElement).checked) draft.value[key]=props.book[key]
  else delete draft.value[key]
}
async function save(){
  saving.value=true
  try{
    const response=await fetch('/api/books/'+props.book.id+'/metadata',{
      method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify(draft.value)
    })
    if(!response.ok) throw Error((await response.text()).trim())
    const saved:Book=await response.json()
    const index=books.value.findIndex(book=>book.id===saved.id)
    if(index>=0) books.value[index]={...saved,tags:books.value[index].tags}
    editing.value=false
  } catch(e){message.value=e instanceof Error?e.message:'无法保存元数据'}
  finally{saving.value=false}
}
</script>

<template>
<section class="metadata">
  <p v-if="book.writer">{{book.writer}}</p>
  <p v-if="book.summary" class="summary">{{book.summary}}</p>
  <button v-if="user?.admin && !editing" @click="openEditor">编辑元数据</button>
  <form v-if="editing" class="metadata-form" @submit.prevent="save">
    <h2>卷册元数据</h2>
    <div v-for="field in fields" :key="field.key">
      <label><input type="checkbox" :checked="field.key in draft" @change="toggle(field.key,$event)"> 手工设置{{field.label}}</label>
      <template v-if="field.key in draft">
        <textarea v-if="field.key==='summary'" :aria-label="field.label" v-model="draft[field.key]" rows="4"/>
        <input v-else :aria-label="field.label" :required="field.key==='title'" v-model="draft[field.key]">
      </template>
      <small v-else>归档值 · {{book.archiveMetadata[field.key] || '未提供'}}</small>
    </div>
    <div class="actions"><button :disabled="saving">保存元数据</button><button type="button" @click="editing=false">取消</button></div>
  </form>
</section>
</template>

<style scoped>
.summary{white-space:pre-line}.metadata-form{display:grid;gap:14px;max-width:480px}.metadata-form label,.metadata-form small{display:block;margin-bottom:6px}.metadata-form input[type=checkbox]{width:auto}.metadata-form input:not([type=checkbox]),.metadata-form textarea{width:100%}
</style>
