<script setup lang="ts">
import {ref} from 'vue'
const props=defineProps<{library:number;series:string;bookId:string}>()
const emit=defineEmits<{saved:[]}>()
const busy=ref(false), status=ref('')
async function apply() {
  status.value=''
  busy.value=true
  try {
    const params=new URLSearchParams({library:String(props.library),series:props.series})
    const response=await fetch('/api/series/cover?'+params,{
      method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify({bookId:props.bookId})
    })
    if(!response.ok)throw Error()
    emit('saved')
    status.value='系列封面已更新'
  } catch { status.value='系列封面保存失败，请重试' }
  finally {busy.value=false}
}
</script>
<template><div><button :disabled="busy" @click="apply">{{bookId?'用此卷作系列封面':'恢复首卷封面'}}</button> <span role="status">{{status}}</span></div></template>
