<script setup lang="ts">
import {ref} from 'vue'
import {accountError,connectionError} from './session'
const props=defineProps<{reader?:{id:number;email:string}}>()
const emit=defineEmits<{done:[];cancel:[]}>()
const current=ref(''), replacement=ref(''), confirm=ref('')
const error=ref(''), busy=ref(false)
defineExpose({busy})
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
<template><form :class="reader ? 'inline-pw-form' : 'account'" @submit.prevent="submit">
  <h2 v-if="!reader">修改密码</h2>
  <label v-if="!reader">当前密码<input required type="password" autocomplete="current-password" v-model="current"></label>
  <label>新密码<input :autofocus="!!reader" required minlength="8" type="password" autocomplete="new-password" v-model="replacement"></label>
  <label>确认新密码<input required type="password" autocomplete="new-password" v-model="confirm"></label>
  <small>修改成功后，所有设备都需要重新登录。</small>
  <p v-if="error" role="alert">{{error}}</p>
  <div class="actions"><button class="primary" :disabled="busy">保存新密码</button><button type="button" :disabled="busy" @click="emit('cancel')">取消</button></div>
</form></template>

<style scoped>
.inline-pw-form {
  display: grid;
  gap: 14px;
}
.inline-pw-form label {
  display: grid;
  gap: 6px;
  font-size: 13px;
  color: var(--text-secondary);
}
.inline-pw-form input {
  width: 100%;
}
</style>
