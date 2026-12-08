<script setup lang="ts">
import {ref} from 'vue'
const emit=defineEmits<{done:[];cancel:[]}>()
const current=ref(''), replacement=ref(''), confirm=ref('')
const error=ref(''), busy=ref(false)
async function submit(){
  error.value=''
  if(replacement.value!==confirm.value){error.value='两次输入的新密码不一致';return}
  busy.value=true
  try{
    const response=await fetch('/api/me/password',{
      method:'PUT',headers:{'Content-Type':'application/json'},
      body:JSON.stringify({current:current.value,replacement:replacement.value})
    })
    if(!response.ok)throw Error((await response.text()).trim())
    emit('done')
  }catch(e){error.value=e instanceof Error?e.message:'无法修改密码'}
  finally{busy.value=false}
}
</script>
<template><form class="account" @submit.prevent="submit">
  <h1>修改密码</h1>
  <label>当前密码<input required type="password" autocomplete="current-password" v-model="current"></label>
  <label>新密码<input required minlength="8" type="password" autocomplete="new-password" v-model="replacement"></label>
  <label>确认新密码<input required type="password" autocomplete="new-password" v-model="confirm"></label>
  <small>修改成功后，所有设备都需要重新登录。</small>
  <p v-if="error" role="alert">{{error}}</p>
  <button :disabled="busy">保存新密码</button><button type="button" :disabled="busy" @click="emit('cancel')">取消</button>
</form></template>
