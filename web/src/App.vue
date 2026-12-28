<script setup lang="ts">
import ConfirmButton from './ConfirmButton.vue'
import GettingStarted from './GettingStarted.vue'
import ThemeSwitch from './ThemeSwitch.vue'
import SidebarResize, {sidebarPreference} from './SidebarResize.vue'
import SidebarBrand from './SidebarBrand.vue'
import LoadingIndicator from './LoadingIndicator.vue'
import AccountMenu from './AccountMenu.vue'
import {Heart, Bookmark, LayoutDashboard, ListOrdered, Minimize} from '@lucide/vue'
import {exitFullscreen, fullscreenMode, useFullscreenSession} from './fullscreen'
import {nextTick, onMounted, onUnmounted, ref, watch} from 'vue'
import MixedSearch from './MixedSearch.vue'
import {useRouter, useRoute} from 'vue-router'
import AccountForm from "./AccountForm.vue"
import {waitForLibraryWrites} from './bookEdits'
import {appVersion, user, refreshSession} from "./session"
import {canOpenShelf, checkCatalogVersion, completedScan, initializeLibraries, libraries, libraryLoadFailed, load, loading, message, scan, scanning} from './library'

const guide = ref<InstanceType<typeof GettingStarted>>()
const guidingReader = ref(false)
const steps = ref<string[]>([])
const router = useRouter()
const route = useRoute()
const startup = ref<'loading' | 'ready' | 'failed'>('loading')
useFullscreenSession()

// Persistent sidebar state: open by default on desktop (>= 900px), closed on mobile
const desktop = window.matchMedia('(min-width: 900px)')
const sidebarOpen = ref(desktop.matches)
const sidebarWidth = ref(sidebarPreference())
function updateLayout() {
  sidebarOpen.value = desktop.matches
  closeLibMenu()
}
const activeLibMenu = ref<string | number | null>(null)

const sidebarTrigger = ref<HTMLButtonElement>()
const sidebarBrand = ref<InstanceType<typeof SidebarBrand>>()
async function showUpdates() {
  sidebarOpen.value = true
  await nextTick()
  sidebarBrand.value?.open()
}
const sidebarNav = ref<HTMLElement>()
async function toggleSidebar(event: MouseEvent) {
  sidebarOpen.value = !sidebarOpen.value
  if (sidebarOpen.value && event.detail === 0) {
    await nextTick()
    sidebarNav.value?.querySelector('a')?.focus()
  }
}
function dismissSidebar() {
  if (desktop.matches) return
  closeSidebarOnMobile()
  sidebarTrigger.value?.focus()
}
function closeSidebarOnMobile() {
  if (!desktop.matches) sidebarOpen.value = false
}
function toggleLibMenu(key: string | number) {
  activeLibMenu.value = activeLibMenu.value === key ? null : key
}
function closeLibMenu() {
  activeLibMenu.value = null
}
function onGlobalClick(e: MouseEvent) {
  const target = e.target as HTMLElement | null
  if (!target?.closest('.lib-menu-anchor')) {
    activeLibMenu.value = null
  }
}

async function init() {
  startup.value = 'loading'
  try {
    const [state] = await Promise.all([refreshSession(), router.isReady()])
    if (user.value) {
      message.value = ''
      if (!state.libraries || !state.version || state.workVersion === undefined) throw Error()
      steps.value = state.guide ?? []
      initializeLibraries(state.libraries, state.version, state.workVersion)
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
    const result = await fetch('/api/logout', {method: 'POST'})
    if (!result.ok) throw Error()
    await signedOut()
  } catch {
    message.value = '退出失败，请重试'
  } finally {
    loggingOut.value = false
  }
}
async function signedOut(notice = '') {
  exitFullscreen()
  libraries.value = []
  user.value = undefined
  message.value = notice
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

onMounted(() => {
  desktop.addEventListener('change', updateLayout)
  init()
  document.addEventListener('click', onGlobalClick)
})
onUnmounted(() => {
  desktop.removeEventListener('change', updateLayout)
  document.removeEventListener('click', onGlobalClick)
})

let toastTimer: ReturnType<typeof setTimeout> | undefined
watch(message, (val) => {
  clearTimeout(toastTimer)
  if (val) {
    toastTimer = setTimeout(() => {
      if (message.value === val) message.value = ''
    }, 3500)
  }
})

const returning = ref(false)
let previous = router.options.history.state
watch(() => route.fullPath, path => {
  const entry = router.options.history.state
  returning.value = Number(entry.position) < Number(previous.position) || previous.back === path
  previous = entry
  closeSidebarOnMobile()
  closeLibMenu()
}, {immediate: true})

watch([() => route.meta.watchCatalogVersion, startup, user, scanning], ([enabled, state, owner, busy], _, cleanup) => {
  if (!enabled || state !== 'ready' || !owner || busy) return
  let interval = 2000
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
      const changed = await checkCatalogVersion(current.signal)
      if (request === current) interval = changed === false ? Math.min(interval * 2, 10000) : 2000
    } catch {
      // Keep the current results and retry while the page is visible.
    } finally {
      if (request === current) {
        request = undefined
        timer = setTimeout(check, interval)
      }
    }
  }
  function visibilityChanged() {
    interval = 2000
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
  timer = setTimeout(check, 2000)
}, {flush: 'sync'})

</script>

<template>
  <div class="app-shell" :style="{'--sidebar-width': 'min('+sidebarWidth+'px, 38vw)'}" :class="{'sidebar-collapsed': !sidebarOpen, 'has-user': !!user,
      'reading': route.name === 'reader' && startup === 'ready' && !!user}">
    <!-- Mobile backdrop -->
    <div v-if="user && sidebarOpen" class="sidebar-backdrop" @click="sidebarOpen = false" aria-hidden="true"></div>

    <!-- Komga-style persistent collapsible left sidebar -->
    <aside v-if="user" class="sidebar" :aria-hidden="!sidebarOpen" :inert="!sidebarOpen" @keydown.esc="dismissSidebar">
      <SidebarBrand ref="sidebarBrand" :key="user.id" :admin="user.admin" :visible="sidebarOpen" @navigate="closeSidebarOnMobile"/>

      <nav id="sidebar-nav" ref="sidebarNav" class="sidebar-nav" aria-label="主导航">
        <div class="nav-group" data-guide="reading">
          <RouterLink to="/" class="nav-item" @click="closeSidebarOnMobile">
            <svg class="menu-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m3 9 9-7 9 7v11a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/><polyline points="9 22 9 12 15 12 15 22"/></svg>
            <span>主页</span>
          </RouterLink>

          <!-- Libraries group with Komga-style quick actions -->
          <div class="nav-group">
            <div class="nav-item-row">
              <RouterLink to="/library" class="nav-item nav-item-grow" @click="closeSidebarOnMobile">
                <svg class="menu-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 19.5v-15A2.5 2.5 0 0 1 6.5 2H20v20H6.5a2.5 2.5 0 0 1 0-5H20"/></svg>
                <span>全部书库</span>
              </RouterLink>
              <div v-if="user?.admin" class="nav-quick-actions lib-menu-anchor">
                <RouterLink to="/manage/libraries" class="icon-btn" title="添加 / 管理书库" aria-label="添加书库" @click="closeSidebarOnMobile">
                  <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"><path d="M12 5v14M5 12h14"/></svg>
                </RouterLink>
                <button type="button" class="icon-btn" title="全部书库操作" aria-label="全部书库操作" @click.stop="toggleLibMenu('all')">
                  <svg width="16" height="16" viewBox="0 0 24 24" fill="currentColor"><circle cx="12" cy="5" r="1.7"/><circle cx="12" cy="12" r="1.7"/><circle cx="12" cy="19" r="1.7"/></svg>
                </button>
                <div v-if="activeLibMenu === 'all'" class="quick-dropdown" role="menu">
                  <ConfirmButton role="menuitem" confirm="确认扫描" :disabled="scanning" @confirm="closeLibMenu(); scan()">扫描全部书库</ConfirmButton>
                  <button type="button" role="menuitem" :disabled="loading" @click="closeLibMenu(); load()">
                    刷新书库列表
                  </button>
                  <RouterLink role="menuitem" to="/manage/libraries" @click="closeLibMenu(); closeSidebarOnMobile()">
                    管理书库
                  </RouterLink>
                </div>
              </div>
            </div>

            <!-- Individual libraries -->
            <div v-for="lib in libraries" :key="lib.id" class="nav-item-row nav-sub-row">
              <RouterLink :to="'/library/' + lib.id" class="nav-item nav-sub-item nav-item-grow" @click="closeSidebarOnMobile">
                <span class="nav-sub-dot" aria-hidden="true"></span>
                <span class="truncate">{{ lib.name }}</span>
              </RouterLink>
              <div v-if="user?.admin" class="nav-quick-actions lib-menu-anchor">
                <button type="button" class="icon-btn" :title="'操作 ' + lib.name" :aria-label="'操作 ' + lib.name" @click.stop="toggleLibMenu(lib.id)">
                  <svg width="15" height="15" viewBox="0 0 24 24" fill="currentColor"><circle cx="12" cy="5" r="1.7"/><circle cx="12" cy="12" r="1.7"/><circle cx="12" cy="19" r="1.7"/></svg>
                </button>
                <div v-if="activeLibMenu === lib.id" class="quick-dropdown" role="menu">
                  <button type="button" role="menuitem" :disabled="scanning" @click="closeLibMenu(); scan(false, lib.id)">
                    扫描此书库
                  </button>
                  <button type="button" role="menuitem" :disabled="loading" @click="closeLibMenu(); load()">
                    刷新书库
                  </button>
                  <RouterLink role="menuitem" to="/manage/libraries" @click="closeLibMenu(); closeSidebarOnMobile()">
                    书库设置
                  </RouterLink>
                </div>
              </div>
            </div>
          </div>
        </div>

        <div class="menu-divider" role="separator"></div>

        <div class="nav-group" data-guide="personal">
          <RouterLink to="/collections" class="nav-item" @click="closeSidebarOnMobile">
            <svg class="menu-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/></svg>
            <span>系列合集</span>
          </RouterLink>
          <RouterLink to="/shared-lists" class="nav-item" @click="closeSidebarOnMobile">
            <ListOrdered class="menu-icon" aria-hidden="true"/>
            <span>我的书单</span>
          </RouterLink>
          <RouterLink to="/favorites" class="nav-item" @click="closeSidebarOnMobile">
            <Heart class="menu-icon" aria-hidden="true"/>
            <span>我的收藏</span>
          </RouterLink>
          <RouterLink to="/readlists" class="nav-item" @click="closeSidebarOnMobile">
            <Bookmark class="menu-icon" aria-hidden="true"/>
            <span>稍后阅读</span>
          </RouterLink>
          <RouterLink to="/history" class="nav-item" @click="closeSidebarOnMobile">
            <svg class="menu-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="10"/><polyline points="12 6 12 12 16 14"/></svg>
            <span>历史记录</span>
          </RouterLink>
        </div>

        <template v-if="user?.admin">
          <div class="menu-divider" role="separator"></div>
          <div class="nav-group" data-guide="server">
            <RouterLink to="/manage/dashboard" class="nav-item" @click="closeSidebarOnMobile">
              <LayoutDashboard class="menu-icon" aria-hidden="true"/>
              <span>服务器看板</span>
            </RouterLink>
            <RouterLink to="/tasks" class="nav-item" @click="closeSidebarOnMobile">
              <svg class="menu-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="22 12 18 12 15 21 9 3 6 12 2 12"/></svg>
              <span>后台任务</span>
            </RouterLink>
            <RouterLink to="/manage/libraries" class="nav-item" @click="closeSidebarOnMobile">
              <svg class="menu-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 0 1 0 2.83 2 2 0 0 1-2.83 0l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-2 2 2 2 0 0 1-2-2v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 0 1-2.83 0 2 2 0 0 1 0-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1-2-2 2 2 0 0 1 2-2h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 0 1 0-2.83 2 2 0 0 1 2.83 0l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 2-2 2 2 0 0 1 2 2v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 0 1 2.83 0 2 2 0 0 1 0 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 2 2 2 2 0 0 1-2 2h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>
              <span>管理书库</span>
            </RouterLink>
            <RouterLink to="/manage/readers/new" class="nav-item" @click="closeSidebarOnMobile">
              <svg class="menu-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M16 21v-2a4 4 0 0 0-4-4H5a4 4 0 0 0-4 4v2"/><circle cx="8.5" cy="7" r="4"/><line x1="20" y1="8" x2="20" y2="14"/><line x1="23" y1="11" x2="17" y2="11"/></svg>
              <span>用户管理</span>
            </RouterLink>
          </div>
        </template>

      </nav>
      <AccountMenu :visible="sidebarOpen" :logging-out="loggingOut" @logout="logout" @navigate="closeSidebarOnMobile" @restart="guide?.restart()"/>
      <SidebarResize v-model="sidebarWidth"/>
    </aside>

    <GettingStarted v-if="user && startup==='ready'" ref="guide" :key="user.id"
      :initial="steps" v-model:sidebar-open="sidebarOpen" v-model:guiding-reader="guidingReader"/>
    <!-- Main workspace column -->
    <div class="app-workspace">
      <header class="topbar">
        <button v-if="user" ref="sidebarTrigger" type="button" class="menu-trigger" :aria-expanded="sidebarOpen" aria-label="切换侧边栏" @click="toggleSidebar">
          <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M4 6h16M4 12h16M4 18h16"/></svg>
        </button>
        <RouterLink v-if="!user" to="/" class="brand topbar-brand">
          <img src="/logo.svg" alt="Hamango" class="brand-logo">
          <span class="brand-text">Hamango</span>
        </RouterLink>
        <div v-else-if="!sidebarOpen" class="topbar-brand brand-identity">
          <RouterLink to="/" class="brand">
            <img src="/logo.svg" alt="" class="brand-logo">
            <span class="brand-text">Hamango</span>
          </RouterLink>
          <button v-if="user.admin" class="program-version" :class="{highlight:sidebarBrand?.available}"
            title="版本与更新" type="button" @click="showUpdates">
            {{appVersion}}<strong v-if="sidebarBrand?.available">有更新</strong>
          </button>
          <span v-else class="program-version">{{appVersion}}</span>
        </div>
        <MixedSearch v-if="user" :key="user.id"/>
        <button v-if="fullscreenMode === 'session' && route.name !== 'reader'" type="button" class="menu-trigger"
          title="退出全屏" aria-label="退出全屏" @click="exitFullscreen"><Minimize :size="18"/></button>
        <ThemeSwitch v-if="user && !sidebarOpen"/>
      </header>
      <div id="image-search-panel"></div>

      <div role="status" v-if="message" class="notice"><span>{{message}}</span> <button @click="message=''">关闭</button></div>
      <p v-if="user && startup === 'ready' && libraryLoadFailed" role="alert" class="notice">
        <span>无法加载书库</span> <button :disabled="loading" @click="load()">重试</button>
      </p>
      <p v-if="startup === 'failed'" class="notice" role="alert">
        <span>无法读取登录状态</span> <button @click="init">重试</button>
      </p>

      <template v-else-if="startup === 'ready' && !user">
        <ThemeSwitch class="login-theme"/>
        <AccountForm @done="init"/>
      </template>
      <main v-else-if="startup === 'ready'" :class="{returning}">
        <p v-if="!canOpenShelf(route.params.library)" class="wrap" role="alert">书库不可用</p>
        <p v-else-if="!route.matched.length" class="wrap" role="alert">页面不存在</p>
        <RouterView v-else :key="route.meta.keepMountedDuringLibraryRefresh ? 0 : completedScan" v-slot="{Component}">
          <component v-if="route.name==='change-password'" :is="Component" @cancel="closeAccountForm" @done="signedOut('密码已修改，请重新登录')"/>
          <component v-else-if="route.name==='reader'" :is="Component" :guiding="guidingReader"/>
          <component v-else :is="Component"/>
        </RouterView>
      </main>
      <LoadingIndicator v-else label="正在加载书库"/>
    </div>
  </div>
</template>
