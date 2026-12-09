<script setup lang="ts">
import {ref} from 'vue'
import {accountError,connectionError} from './session'
const props=defineProps<{reader?:{id:number;email:string}}>()
const emit=defineEmits<{done:[];cancel:[]}>()
const current=ref(''), replacement=ref(''), confirm=ref('')
const error=ref(''), busy=ref(false)
async function submit(){
  if (busy.value) return
  error.value=''
  if(replacement.value!==confirm.value){error.value='两次输入的新密码不一致';return}
  busy.value=true
  try{
    const response=await fetch(props.reader?'/api/readers/'+props.reader.id+'/password':'/api/me/password',{
      method:'PUT',headers:{'Content-Type':'application/json'},
      body:JSON.stringify({current:current.value,replacement:replacement.value})
    })
    if (!response.ok) {
      error.value = await accountError(response)
      return
    }
    emit('done')
  }catch{error.value=connectionError}
  finally{busy.value=false}
}
</script>
<template><form class="account" @submit.prevent="submit">
  <h2>{{reader?'重置密码 · '+reader.email:'修改密码'}}</h2>
  <label v-if="!reader">当前密码<input required type="password" autocomplete="current-password" v-model="current"></label>
  <label>新密码<input required minlength="8" type="password" autocomplete="new-password" v-model="replacement"></label>
  <label>确认新密码<input required type="password" autocomplete="new-password" v-model="confirm"></label>
  <small>修改成功后，所有设备都需要重新登录。</small>
  <p v-if="error" role="alert">{{error}}</p>
  <button :disabled="busy">保存新密码</button><button type="button" :disabled="busy" @click="emit('cancel')">取消</button>
</form></template>
