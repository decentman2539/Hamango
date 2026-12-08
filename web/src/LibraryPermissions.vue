<script setup lang="ts">
import {onMounted,ref} from 'vue'
import {libraries,message} from './library'
interface Reader {id:number;email:string;permissions?:Record<number,boolean>}
const readers=ref<Reader[]>([])
const busy=ref(false)
onMounted(async()=>{
 try{const res=await fetch('/api/readers');if(!res.ok)throw Error();readers.value=await res.json()}
 catch{message.value='无法读取读者名单'}
})
async function toggle(reader:Reader,id:number,event:Event){
 const input=event.target as HTMLInputElement
 const allowed=input.checked
 busy.value=true
 try{
  const res=await fetch('/api/readers/'+reader.id+'/libraries/'+id,{method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify(allowed)})
  if(!res.ok)throw Error()
  reader.permissions={...reader.permissions,[id]:allowed}
 }catch{input.checked=!allowed;message.value='权限保存失败'}
 finally{busy.value=false}
}
</script>
<template><section><h2>读者可访问的书库</h2>
<p v-if="!readers.length">暂无读者</p>
<fieldset v-for="reader in readers" :key="reader.id"><legend>{{reader.email}}</legend>
<label v-for="lib in libraries" :key="lib.id"><input type="checkbox" :disabled="busy" :checked="reader.permissions?.[lib.id] ?? (lib.id===1)" @change="toggle(reader,lib.id,$event)">{{lib.name}}</label>
</fieldset></section></template>
