<script setup lang="ts">
import {ref} from 'vue'
import {claim} from './session'
const props=defineProps<{createReader?:boolean}>()
const emit=defineEmits<{done:[];cancel:[]}>()
const email=ref(''), password=ref(''), error=ref(''), busy=ref(false)
const remember=ref(false)
async function submit(){
 if (busy.value) return
 busy.value=true
 error.value=''
 try{
  const action=props.createReader?'users':claim.value?'claim':'login'
  const response=await fetch('/api/'+action,{
    method:'POST',headers:{'Content-Type':'application/json'},
    body:JSON.stringify({email:email.value,password:password.value,remember:remember.value})
  })
  if (!response.ok) {
    const reason = response.status < 500 ? (await response.text()).trim() : ''
    error.value = reason || '服务暂时不可用，请稍后重试'
    return
  }
  password.value=''
  emit('done')
 } catch { error.value='无法连接服务，请检查网络后重试' }
 finally{busy.value=false}
}
</script>
<template><form class="account" @submit.prevent="submit">
<h1>{{createReader?'添加读者':claim?'创建管理员账号':'登录 MangaGopher'}}</h1>
<label>邮箱<input required type="email" autocomplete="username" v-model="email"></label>
<label>密码<input required :minlength="createReader||claim?8:1" type="password" :autocomplete="createReader||claim?'new-password':'current-password'" v-model="password"></label>
<small v-if="createReader||claim">密码至少 8 个字符</small>
<label v-if="!createReader" class="remember-login"><input type="checkbox" v-model="remember">记住我（30 天）</label>
<p role="alert" v-if="error">{{error}}</p><button class="primary" :disabled="busy">{{createReader?'添加读者':claim?'创建并登录':'登录'}}</button>
<button v-if="createReader" type="button" :disabled="busy" @click="emit('cancel')">取消</button>
</form></template>

<style scoped>
.account .remember-login {
  display: flex;
  align-items: center;
  gap: 8px;
}
.remember-login input {
  width: 1rem;
  height: 1rem;
  margin: 0;
  accent-color: #efad37;
}
</style>
