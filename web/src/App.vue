<script setup lang="ts">
import {onMounted,onUnmounted,ref} from 'vue'
import {useRouter} from 'vue-router'
import AccountForm from "./AccountForm.vue"
import {user,refreshSession} from "./session"
import {books,catalogLoaded,libraries,load,loading,message,scan,scanning} from './library'
const router=useRouter(), menu=ref(false), search=ref('')
const ready=ref(false), adding=ref(false)
const needsCatalog=(path:string)=>!/^\/(library|series|book|tasks|manage)(\/|$)/.test(path)
const removeGuard=router.beforeResolve(async to=>{
 if(ready.value && user.value && !catalogLoaded.value && needsCatalog(to.path))await load(true)
})
onUnmounted(removeGuard)
async function init(){
 try {await refreshSession();await router.isReady();if(user.value)await load(needsCatalog(router.currentRoute.value.path));ready.value=true}
 catch{message.value='无法连接服务，请刷新重试'}
}
async function logout(){
 const result=await fetch('/api/logout',{method:'POST'})
 if(!result.ok){message.value='退出失败';return}
 catalogLoaded.value=false;books.value=[];user.value=undefined;menu.value=false;adding.value=false;message.value=''
 await router.replace('/')
}
onMounted(init)
function submit(){router.push({path:'/library',query:{q:search.value}})}
</script>
<template>
<header><button v-if="user" aria-label="导航菜单" @click="menu=!menu">☰</button><RouterLink to="/" class="brand">MangaGopher</RouterLink>
<form v-if="user" @submit.prevent="submit"><input v-model="search" aria-label="搜索系列和书籍" placeholder="搜索系列和书籍"></form></header>
<aside v-if="menu"><RouterLink to="/" @click="menu=false">主页</RouterLink><RouterLink to="/history" @click="menu=false">历史记录</RouterLink><RouterLink to="/library" @click="menu=false">全部书库</RouterLink><RouterLink v-for="lib in libraries" :key="lib.id" :to="'/library/'+lib.id" @click="menu=false">{{lib.name}}</RouterLink><RouterLink v-if="user?.admin" to="/tasks" @click="menu=false">后台任务</RouterLink><RouterLink v-if="user?.admin" to="/manage/libraries" @click="menu=false">管理书库</RouterLink><RouterLink to="/collections" @click="menu=false">系列合集</RouterLink><RouterLink to="/readlists" @click="menu=false">阅读列表</RouterLink><button v-if="user?.admin" :disabled="scanning" @click="menu=false;scan()">扫描书库</button><button v-if="user?.admin" @click="adding=true;menu=false">添加读者</button><button @click="logout">退出登录</button></aside>
<div role="status" v-if="message" class="notice">{{message}} <button @click="message=''">关闭</button></div>
<AccountForm v-if="ready&&!user" @done="init"/><section v-else-if="adding"><AccountForm create-reader @done="adding=false;message='读者已添加'"/><button @click="adding=false">取消</button></section><main v-else-if="ready&&!loading"><RouterView/></main><p v-else>正在加载书库…</p>
</template>
