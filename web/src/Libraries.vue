<script setup lang="ts">
import {ref} from 'vue'
import LibraryPermissions from './LibraryPermissions.vue'
import {useRouter} from 'vue-router'
import {user} from './session'
import {libraries,load} from './library'

const name=ref('')
const path=ref('')
const error=ref('')
const saving=ref(false)
const router=useRouter()

async function addLibrary() {
  error.value=''
  saving.value=true
  try {
    const response=await fetch('/api/libraries',{
      method:'POST',
      headers:{'Content-Type':'application/json'},
      body:JSON.stringify({name:name.value,path:path.value})
    })
    if(!response.ok) throw Error((await response.text()).trim())
    const library=await response.json()
    await load()
    await router.push('/library/'+library.id)
  } catch(e) {
    error.value=e instanceof Error?e.message:'无法添加书库'
  } finally {
    saving.value=false
  }
}
</script>

<template>
<section class="wrap">
  <h1>管理书库</h1>
  <ul class="lists"><li v-for="library in libraries" :key="library.id">
    <RouterLink :to="'/library/'+library.id">{{library.name}}</RouterLink>
  </li></ul>
  <form v-if="user?.admin" class="library-form" @submit.prevent="addLibrary">
    <h2>添加书库</h2>
    <label>书库名称<input v-model="name" required></label>
    <label>服务器上的绝对目录<input v-model="path" required placeholder="/books/comics"></label>
    <button :disabled="saving">{{saving?'正在扫描…':'添加并扫描'}}</button>
    <p v-if="error" role="alert">{{error}}</p>
  </form><LibraryPermissions v-if="user?.admin"/>
</section>
</template>
