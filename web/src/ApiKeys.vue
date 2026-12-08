<script setup lang="ts">
const syncURL=location.origin+"/koreader"
import {onMounted,ref} from 'vue'
interface Key { id:number; label:string }
const keys=ref<Key[]>([])
const label=ref(''), secret=ref(''), error=ref('')
const ready=ref(false), busy=ref(false), confirming=ref<number>()
const endpoint='/api/me/api-keys'

async function load(){
  error.value=''
  try{
    const response=await fetch(endpoint)
    if(!response.ok)throw Error()
    keys.value=await response.json()
    ready.value=true
  }catch{error.value='无法加载密钥'}
}
async function create(){
  busy.value=true
  error.value=''
  secret.value=''
  try{
    const response=await fetch(endpoint,{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({label:label.value})})
    if(!response.ok)throw Error((await response.text()).trim())
    const key=await response.json()
    keys.value.push({id:key.id,label:key.label})
    secret.value=key.key
    label.value=''
  }catch(e){error.value=e instanceof Error?e.message:'无法创建密钥'}
  finally{busy.value=false}
}
async function revoke(id:number){
  busy.value=true
  error.value=''
  try{
    const response=await fetch(endpoint+'/'+id,{method:'DELETE'})
    if(!response.ok && response.status!==404)throw Error()
    keys.value=keys.value.filter(key=>key.id!==id)
    confirming.value=undefined
    secret.value=''
  }catch{error.value='撤销失败，请重试'}
  finally{busy.value=false}
}
onMounted(load)
</script>
<template>
<section class="wrap">
  <h1>API 密钥</h1>
  <p><a href="/opds/v2/catalog">OPDS 2.0 书库目录</a></p>
  <p>KOReader 进度同步：服务器地址 <code>{{syncURL}}</code>，用户名填 API 密钥，密码可填任意值。选择按文件内容匹配。</p>
  <p v-if="error" role="alert">{{error}} <button v-if="!ready" @click="load">重试</button></p>
  <template v-if="ready">
    <form @submit.prevent="create">
      <label>密钥名称 <input v-model.trim="label" required placeholder="例如：平板阅读器"></label>
      <button :disabled="busy">创建密钥</button>
    </form>
    <section v-if="secret">
      <label>新密钥（仅显示一次） <input readonly :value="secret" @focus="($event.target as HTMLInputElement).select()"></label>
      <p>在客户端的 X-API-Key 请求头中使用此密钥。</p>
      <button @click="secret=''">已保存</button>
    </section>
    <p v-if="!keys.length">暂无密钥</p>
    <ul><li v-for="key in keys" :key="key.id">
      {{key.label}}
      <template v-if="confirming===key.id">
        <button :disabled="busy" @click="revoke(key.id)">确认撤销</button>
        <button :disabled="busy" @click="confirming=undefined">取消</button>
      </template>
      <button v-else :disabled="busy" @click="confirming=key.id">撤销</button>
    </li></ul>
  </template>
</section>
</template>
