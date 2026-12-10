<script setup lang="ts">
import {computed,onBeforeUnmount,ref} from 'vue'
import {getSummaries,saveReadList,type ListSummary} from './readlists'

const props=defineProps<{books:string[]; disabled:boolean}>()
const emit=defineEmits<{saved:[string]}>()
const dialog=ref<HTMLDialogElement>()
const lists=ref<ListSummary[]>([])
const destination=ref<number | null>(null)
const name=ref('')
const saving=ref(false)
const loading=ref(false)
const busy=computed(() => saving.value || loading.value)
let request: AbortController | undefined
function cancelLoad(){
  request?.abort()
}
onBeforeUnmount(cancelLoad)
const error=ref('')
const loadFailed=ref(false)

function open(){
  name.value=''
  dialog.value?.showModal()
  void loadLists()
}

async function loadLists(){
  loadFailed.value=false
  error.value=''
  cancelLoad()
  const controller = new AbortController()
  request = controller
  loading.value=true
  lists.value=[]
  destination.value=null
  try{
    const result=await getSummaries(undefined,controller.signal)
    if(controller.signal.aborted)return
    lists.value=result
    destination.value=lists.value[0]?.id ?? 0
  }catch{
    if(!controller.signal.aborted)loadFailed.value=true
  }finally{
    if(request===controller){
      loading.value=false
      request=undefined
    }
  }
}

async function save(){
  if(busy.value || destination.value===null || !props.books.length)return
  saving.value=true
  error.value=''
  try{
    const list=lists.value.find(item=>item.id===destination.value)
    let added=props.books.length
    if(list){
      const response=await fetch('/api/readlists/'+list.id+'/members',{
        method:'PATCH',headers:{'Content-Type':'application/json'},
        body:JSON.stringify({action:'append',books:props.books,revision:list.revision})
      })
      if(response.status===409 || response.status===404){
        lists.value=await getSummaries()
        if(lists.value.some(item=>item.id===destination.value)){
          error.value='书单已变更，请核对后重新添加'
        }else{
          destination.value=null
          error.value='目标书单已删除，请重新选择'
        }
        return
      }
      if(!response.ok)throw Error((await response.text()).trim())
      added=(await response.json()).added
    }else{
      if(destination.value!==0 || !name.value.trim())return
      await saveReadList({id:0,revision:0,name:name.value.trim(),books:props.books})
    }
    dialog.value?.close()
    emit('saved',added ? '已向书单添加 '+added+' 卷' : '所选卷册已在书单中')
  }catch(e){error.value=e instanceof Error ? e.message : '无法保存书单'}
  finally{saving.value=false}
}
</script>
<template>
  <button :disabled="disabled" @click="open">加入阅读列表</button>
  <dialog ref="dialog" aria-label="加入阅读列表" @cancel="saving ? $event.preventDefault() : cancelLoad()">
    <form @submit.prevent="save">
      <h2>加入阅读列表</h2>
      <label v-if="!loadFailed">目标书单
        <select v-model="destination" :disabled="busy">
          <option v-if="destination===null" :value="null" disabled>请选择书单</option>
          <option v-for="list in lists" :key="list.id" :value="list.id">{{list.name}}</option>
          <option :value="0">新建阅读列表</option>
        </select>
      </label>
      <label v-if="destination===0">书单名称 <input v-model="name" required :disabled="busy"></label>
      <p v-if="loadFailed" role="alert">无法读取书单 <button type="button" @click="loadLists">重试</button></p>
      <p v-else-if="error" role="alert">{{error}}</p>
      <div class="actions">
        <button :disabled="busy || destination===null || (destination===0 && !name.trim())">确认添加</button>
        <button type="button" :disabled="saving" @click="cancelLoad();dialog?.close()">取消</button>
      </div>
    </form>
  </dialog>
</template>
<style scoped>
dialog{background:#272727;color:inherit;border:1px solid #666;border-radius:6px;max-width:95vw}
dialog::backdrop{background:#0009}
form,label{display:grid;gap:12px} h2{margin:0}
</style>
