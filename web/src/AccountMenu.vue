<script setup lang="ts">
import {ref, watch} from 'vue'
import {Camera, CircleHelp, KeyRound, LockKeyhole, LogOut, Trash2} from '@lucide/vue'
import {user, accountError} from './session'
import {message} from './library'
import ConfirmButton from './ConfirmButton.vue'
import UserAvatar from './UserAvatar.vue'

const props = defineProps<{visible:boolean; loggingOut:boolean}>()
const emit = defineEmits<{logout:[]; restart:[]; navigate:[]}>()
const expanded = ref(false)
const busy = ref(false)
const region = ref<HTMLElement>()
const trigger = ref<HTMLButtonElement>()
const input = ref<HTMLInputElement>()
function escape(event:KeyboardEvent) {
  if (!expanded.value) return
  event.stopPropagation()
  close()
}
function close() {
  expanded.value = false
  trigger.value?.focus({preventScroll:true})
}
watch(() => props.visible, () => expanded.value = false)
watch(expanded, (open, _, cleanup) => {
  if (!open) return
  function outside(event:Event) {
    if (!region.value?.contains(event.target as Node)) expanded.value = false
  }
  document.addEventListener('pointerdown', outside, true)
  document.addEventListener('focusin', outside)
  cleanup(() => {
    document.removeEventListener('pointerdown', outside, true)
    document.removeEventListener('focusin', outside)
  })
})

async function thumbnail(file:File) {
  const image = await createImageBitmap(file)
  const canvas = document.createElement('canvas')
  canvas.width = canvas.height = 128
  try {
    const size = Math.min(image.width, image.height)
    const ctx = canvas.getContext('2d')!
    ctx.fillStyle = '#fff'
    ctx.fillRect(0,0,128,128)
    ctx.drawImage(image,(image.width-size)/2,(image.height-size)/2,size,size,0,0,128,128)
  } finally { image.close() }
  return new Promise<Blob>((resolve,reject) => canvas.toBlob(blob => blob ? resolve(blob) : reject(), 'image/jpeg', .92))
}
async function update(file?:File) {
  const owner = user.value
  if (!owner || busy.value) return
  if (file && file.size > 10*1024*1024) { message.value = '请选择小于 10 MiB 的图片'; return }
  busy.value = true
  try {
    const body = file && await thumbnail(file)
    if (user.value !== owner) return
    const response = await fetch('/api/me/avatar', {method:file?'PUT':'DELETE', body})
    if (user.value !== owner) return
    if (!response.ok) { message.value = await accountError(response); return }
    owner.avatar = file ? (await response.json()).avatar : undefined
    close()
  } catch {
    if (user.value === owner) message.value = '头像更新失败，请检查图片和网络后重试'
  } finally { busy.value = false }
}
function choose() {
  const file = input.value?.files?.[0]
  if (file) { input.value!.value = ''; void update(file) }
}
</script>

<template>
  <footer v-if="user" class="account-bar">
    <div ref="region" class="profile" @keydown.esc="escape">
      <button ref="trigger" type="button" class="account-trigger" aria-label="账户菜单" :title="user.email"
        :aria-expanded="expanded" @click="expanded = !expanded">
        <UserAvatar :account="user"/>
        <span class="identity"><span class="truncate">{{user.email}}</span><small>{{user.admin ? '管理员' : '读者'}}</small></span>
      </button>
      <input ref="input" type="file" accept="image/jpeg,image/png,image/webp" hidden @change="choose">
      <div v-if="expanded" class="account-popover" role="group" aria-label="账户设置">
        <button :disabled="busy" @click="input?.click()"><Camera/>{{ busy ? '正在更新…' : user.avatar ? '更换头像' : '设置头像' }}</button>
        <button v-if="user.avatar" :disabled="busy" @click="update()"><Trash2/>移除头像</button>
        <hr>
        <RouterLink to="/account/api-keys" @click="expanded=false; emit('navigate')"><KeyRound/>API 密钥</RouterLink>
        <RouterLink to="/account/password" @click="expanded=false; emit('navigate')"><LockKeyhole/>修改密码</RouterLink>
        <button @click="close(); emit('restart')"><CircleHelp/>重新开始新手引导</button>
      </div>
    </div>
    <ConfirmButton class="logout" title="退出登录" confirm="确认退出" :disabled="loggingOut || busy" @confirm="emit('logout')">
      <LogOut :size="18" aria-hidden="true"/>
    </ConfirmButton>
  </footer>
</template>

<style scoped>
.account-bar {position:relative; display:flex; align-items:center; gap:4px; flex:none; border-top:1px solid var(--border-subtle);
  padding:10px 10px max(10px,env(safe-area-inset-bottom))}
.profile {min-width:0; flex:1}
button, a {background:transparent; border:0; color:var(--text-secondary); font-size:14px}
.account-trigger {display:flex; width:100%; padding:6px; justify-content:flex-start; gap:10px; text-align:left; color:var(--text-primary)}
.identity {display:grid; gap:3px; min-width:0; font-size:13px; font-weight:600}
small {font-size:12px; font-weight:400; color:var(--text-muted)}
.logout {padding:8px; min-width:36px; min-height:36px; font-size:13px}
.logout:hover {color:var(--error)}
.account-popover {position:absolute; bottom:calc(100% + 4px); left:10px; right:10px; max-height:calc(100dvh - 100px);
  overflow:auto; background:var(--bg-elevated); box-shadow:var(--shadow-lg); border:1px solid var(--border-strong); border-radius:12px; padding:6px}
.account-popover :is(button,a) {display:flex; align-items:center; justify-content:flex-start; width:100%; gap:10px; padding:10px; border-radius:6px}
.account-popover svg {width:17px; height:17px}
hr {border:none; border-top:1px solid var(--border-subtle); margin:4px}
button:hover:not(:disabled), a:hover, .account-trigger[aria-expanded=true] {background:var(--bg-hover); color:var(--text-primary)}
</style>
