<script setup lang="ts">
import {onMounted,ref,watch} from 'vue'
import {useRouter,useRoute} from 'vue-router'
import AccountForm from "./AccountForm.vue"
import {waitForLibraryWrites} from './bookEdits'
import {user,refreshSession} from "./session"
import {checkCatalogVersion,completedScan,initializeCatalogVersion,libraries,libraryLoadFailed,load,loading,message,scan,scanning} from './library'
const router=useRouter(), menu=ref<HTMLElement>(), search=ref('')
const startup = ref<'loading' | 'ready' | 'failed'>('loading')
async function init() {
  startup.value = 'loading'
  try {
    await refreshSession()
    await router.isReady()
    if (user.value) {
      message.value = ''
      await Promise.all([initializeCatalogVersion(), load()])
    }
    startup.value = 'ready'
  } catch {
    startup.value = 'failed'
  }
}
const loggingOut = ref(false)
async function logout() {
  if (loggingOut.value) return
  loggingOut.value = true
  try {
    await waitForLibraryWrites()
    const result = await fetch('/api/logout', {method:'POST'})
    if (!result.ok) throw Error()
    await signedOut()
  } catch {
    message.value = '退出失败，请重试'
  } finally {
    loggingOut.value = false
  }
}
async function signedOut(notice=''){
 search.value = ''
 libraries.value=[];user.value=undefined;message.value=notice
 await router.replace('/')
}
function closeAccountForm() {
 if (router.options.history.state.back) router.back()
 else router.replace('/')
}
function readerAdded() {
 message.value = '读者已添加'
 closeAccountForm()
}
onMounted(init)
const route=useRoute()
watch(() => route.fullPath, () => {
  menu.value?.hidePopover()
  if (route.path === '/search') search.value = String(route.query.q || '')
}, {immediate:true})
watch([() => route.meta.watchCatalogVersion, startup, user, scanning], ([enabled, state, owner, busy], _, cleanup) => {
  if (!enabled || state !== 'ready' || !owner || busy) return
  let request: AbortController | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  function stop() {
    clearTimeout(timer)
    request?.abort()
    request = undefined
  }
  async function check() {
    if (request || document.visibilityState !== 'visible') return
    clearTimeout(timer)
    const current = new AbortController()
    request = current
    try {
      await checkCatalogVersion(current.signal)
    } catch {
      // Keep the current results and retry while the page is visible.
    } finally {
      if (request === current) {
        request = undefined
        timer = setTimeout(check, 2000)
      }
    }
  }
  function visibilityChanged() {
    if (document.visibilityState === 'visible') void check()
    else stop()
  }
  document.addEventListener('visibilitychange', visibilityChanged)
  window.addEventListener('focus', check)
  cleanup(() => {
    stop()
    document.removeEventListener('visibilitychange', visibilityChanged)
    window.removeEventListener('focus', check)
  })
  void check()
}, {flush:'sync'})

function submit() {
  const q = search.value.trim()
  if (q || route.path === '/search') {
    router.push({path: '/search', query: {q: q || undefined}})
  }
}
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
  <button v-if="user?.admin" :disabled="scanning" @click="menu?.hidePopover();scan()">扫描全部书库</button>
  <RouterLink v-if="user?.admin" to="/manage/readers/new" @click="menu?.hidePopover()">添加读者</RouterLink>
  <RouterLink to="/account/api-keys" @click="menu?.hidePopover()">API 密钥</RouterLink>
  <RouterLink to="/account/password" @click="menu?.hidePopover()">修改密码</RouterLink>
  <button :disabled="loggingOut" @click="logout">退出登录</button>
</nav>
<div role="status" v-if="message" class="notice">{{message}} <button @click="message=''">关闭</button></div>
<p v-if="user && startup === 'ready' && libraryLoadFailed" role="alert" class="notice">
  无法加载书库 <button :disabled="loading" @click="load()">重试</button>
</p>
<p v-if="startup === 'failed'" class="notice" role="alert">
  无法读取登录状态 <button @click="init">重试</button>
</p>
<AccountForm v-else-if="startup === 'ready' && !user" @done="init"/>
<main v-else-if="startup === 'ready'">
  <RouterView :key="route.meta.keepMountedDuringLibraryRefresh ? 0 : completedScan" v-slot="{Component}">
    <component v-if="route.name==='change-password'" :is="Component" @cancel="closeAccountForm" @done="signedOut('密码已修改，请重新登录')"/>
    <template v-else-if="route.name==='add-reader'">
      <component v-if="user?.admin" :is="Component" create-reader @done="readerAdded" @cancel="closeAccountForm"/>
      <p v-else>需要管理员权限</p>
    </template>
    <component v-else :is="Component"/>
  </RouterView>
</main>
<p v-else>正在加载书库…</p>
</template>
