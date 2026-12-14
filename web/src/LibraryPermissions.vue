<script setup lang="ts">
import LoadingIndicator from './LoadingIndicator.vue'
import {onMounted,ref} from 'vue'
import ChangePassword from "./ChangePassword.vue"
import {libraries,message} from './library'
interface Reader {id:number;email:string;download:boolean;permissions?:Record<string,boolean>}
const readers=ref<Reader[]>([])
const editing=ref<number>()
const busy=ref(false)
const listState=ref<'loading'|'ready'|'failed'>('loading')
async function loadReaders(){
 listState.value='loading'
 try{
  const response=await fetch('/api/readers')
  if(!response.ok)throw Error()
  readers.value=await response.json()
  listState.value='ready'
 }catch{
  listState.value='failed'
 }
}
onMounted(loadReaders)
async function toggle(reader:Reader,id:string,event:Event){
 const input=event.target as HTMLInputElement
 const allowed=input.checked
 busy.value=true
 try{
  const res=await fetch('/api/readers/'+reader.id+'/'+(id==='download'?id:'libraries/'+id),{method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify(allowed)})
  if(!res.ok)throw Error()
  if(id==='download')reader.download=allowed
  else reader.permissions={...reader.permissions,[id]:allowed}
 }catch{input.checked=!allowed;message.value='权限保存失败'}
 finally{busy.value=false}
}
</script>
<template><section><h2>读者可访问的书库</h2>
<p v-if="listState==='failed'" role="alert"><span>无法读取读者名单</span> <button @click="loadReaders">重试</button></p>
<LoadingIndicator v-else-if="listState==='loading'" inline label="正在读取读者名单"/>
<p v-else-if="!readers.length">暂无读者</p>
<fieldset v-for="reader in readers" :key="reader.id"><legend>{{reader.email}}</legend>
<label v-for="lib in libraries" :key="lib.id"><input type="checkbox" :disabled="busy" :checked="reader.permissions?.[lib.id] ?? false" @change="toggle(reader,lib.id,$event)">{{lib.name}}</label>
<label><input type="checkbox" :disabled="busy" :checked="reader.download" @change="toggle(reader,'download',$event)">允许下载原文件</label>
<ChangePassword v-if="editing===reader.id" :reader="reader" @cancel="editing=undefined" @done="editing=undefined;message='读者密码已重置'"/>
<button v-else @click="editing=reader.id">重置读者密码</button>
</fieldset></section></template>

<style scoped>
fieldset { min-inline-size:0 }
legend, fieldset label { max-width:100%; overflow-wrap:anywhere }
</style>
