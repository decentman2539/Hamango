<script setup lang="ts">
import {onMounted,ref,watch} from 'vue'
import {useRouter,useRoute} from 'vue-router'
import ChangePassword from './ChangePassword.vue'
import AccountForm from "./AccountForm.vue"
import {user,refreshSession} from "./session"
import {libraries,load,loading,message,scan,scanning} from './library'
const router=useRouter(), menu=ref<HTMLElement>(), search=ref('')
const ready=ref(false), adding=ref(false), changing=ref(false)
async function init(){
 try {await refreshSession();await router.isReady();if(user.value)await load();ready.value=true}
 catch{message.value='无法连接服务，请刷新重试'}
}
async function logout(){
 const result=await fetch('/api/logout',{method:'POST'})
 if(!result.ok){message.value='退出失败';return}
 await signedOut()
}
async function signedOut(notice=''){
 changing.value=false;libraries.value=[];user.value=undefined;adding.value=false;message.value=notice
 await router.replace('/')
}
onMounted(init)
const route=useRoute()
watch(()=>route.fullPath,()=>{if(route.path==='/search')search.value=String(route.query.q || '')},{immediate:true})
function submit(){const q=search.value.trim();if(q)router.push({path:'/search',query:{q}})}
</script>
<template>
<header><button v-if="user" aria-label="导航菜单" popovertarget="site-menu">☰</button><RouterLink to="/" class="brand">MangaGopher</RouterLink>
<form v-if="user" @submit.prevent="submit"><input v-model="search" aria-label="搜索书库" placeholder="搜索书库"></form></header>
<nav v-if="user" id="site-menu" ref="menu" popover="auto" aria-label="主导航">
  <RouterLink to="/" @click="menu?.hidePopover()">主页</RouterLink>
  <RouterLink to="/history" @click="menu?.hidePopover()">历史记录</RouterLink>
  <RouterLink to="/library" @click="menu?.hidePopover()">全部书库</RouterLink>
  <RouterLink v-for="lib in libraries" :key="lib.id" :to="'/library/'+lib.id" @click="menu?.hidePopover()">{{lib.name}}</RouterLink>
  <RouterLink v-if="user?.admin" to="/tasks" @click="menu?.hidePopover()">后台任务</RouterLink>
  <RouterLink v-if="user?.admin" to="/manage/libraries" @click="menu?.hidePopover()">管理书库</RouterLink>
  <RouterLink to="/collections" @click="menu?.hidePopover()">系列合集</RouterLink>
  <RouterLink to="/readlists" @click="menu?.hidePopover()">阅读列表</RouterLink>
  <button v-if="user?.admin" :disabled="scanning" @click="menu?.hidePopover();scan()">扫描书库</button>
  <button v-if="user?.admin" @click="adding=true;menu?.hidePopover()">添加读者</button>
  <RouterLink to="/account/api-keys" @click="menu?.hidePopover()">API 密钥</RouterLink>
  <button @click="changing=true;adding=false;menu?.hidePopover()">修改密码</button>
  <button @click="logout">退出登录</button>
</nav>
<div role="status" v-if="message" class="notice">{{message}} <button @click="message=''">关闭</button></div>
<AccountForm v-if="ready&&!user" @done="init"/><ChangePassword v-else-if="changing" @cancel="changing=false" @done="signedOut('密码已修改，请重新登录')"/><section v-else-if="adding"><AccountForm create-reader @done="adding=false;message='读者已添加'"/><button @click="adding=false">取消</button></section><main v-else-if="ready&&!loading"><RouterView/></main><p v-else>正在加载书库…</p>
</template>
