<script setup lang="ts">
import {nextTick,ref} from 'vue'
import LibraryPermissions from './LibraryPermissions.vue'
import {useRouter} from 'vue-router'
import {useVolumeImport} from './volumeImport'
import {user} from './session'
import {completedScan, libraries, scan, scanning, type LibrarySource} from './library'

const name=ref('')
const path=ref('')
const error=ref('')
const saving=ref(false)
const router=useRouter()

const {importing, results, activeFile, skippedUploads, retryBatch, retryUpload, resultLibrary, importVolume, uploadPercent, cancelUpload} = useVolumeImport()

const offline = ref<{id:number; message:string; revision?:string}>()
async function checkOffline(id: number) {
  closeActions(id)
  const state = {id, message:'正在检查离线卷册…'}
  offline.value = state
  try {
    const response = await fetch(`/api/libraries/${id}/offline`)
    if (offline.value?.id !== id) return
    if (!response.ok) throw Error((await response.text()).trim())
    const {count, revision} = await response.json()
    if (offline.value?.id === id) offline.value = {id, message:`${count} 卷离线`, revision:count ? revision : undefined}
  } catch (cause) {
    if (offline.value?.id === id) offline.value = {id, message: cause instanceof Error ? cause.message : '无法检查离线卷册'}
  }
}

async function clearOffline(id: number, revision: string) {
  offline.value = {id, message:'正在清理离线卷册…'}
  try {
    const response = await fetch(`/api/libraries/${id}/offline`, {
      method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(revision),
    })
    if (!response.ok) throw Error((await response.text()).trim())
    const result = await response.json()
    if (offline.value?.id === id) offline.value = {id, message:`已清理 ${result.count} 卷`}
  } catch (cause) {
    if (offline.value?.id === id) offline.value = {id, message:cause instanceof Error ? cause.message : '无法清理离线卷册'}
  }
}

const editing = ref<number>()
const draft = ref('')
const renameError = ref('')
const renaming = ref(false)
const nameInputs = ref<HTMLInputElement[]>([])

let renameButton: HTMLButtonElement | null = null

async function closeRename() {
  const button = renameButton
  const active = document.activeElement
  const restoreFocus = active === document.body || !!active?.closest('.rename')
  editing.value = undefined
  await nextTick()
  if (restoreFocus) button?.focus()
}

function closeActions(id: number) {
  document.getElementById(`library-actions-${id}`)?.hidePopover()
}

async function editName(library: LibrarySource) {
  closeActions(library.id)
  renameButton = document.querySelector<HTMLButtonElement>(`[popovertarget="library-actions-${library.id}"]`)
  editing.value = library.id
  draft.value = library.name
  renameError.value = ''
  await nextTick()
  nameInputs.value[0]?.select()
}

async function saveName(id:number) {
  if (renaming.value) return
  const editor = user.value
  renaming.value = true
  renameError.value = ''
  try {
    const response = await fetch('/api/libraries/'+id, {
      method:'PATCH',
      headers:{'Content-Type':'application/json'},
      body:JSON.stringify({name:draft.value})
    })
    if (!response.ok) throw Error((await response.text()).trim() || '无法保存书库名称，请重试')
    const updated = await response.json()
    if (user.value !== editor) return
    libraries.value = libraries.value.map(source => source.id === id ? updated : source)
    renaming.value = false
    await closeRename()
  } catch (e) {
    renameError.value = e instanceof Error ? e.message : '无法保存书库名称'
  } finally {
    renaming.value = false
  }
}

const scheduled = ref<number>()
const scanHours = ref(0)
const scheduleError = ref('')
const savingSchedule = ref(false)
const scheduleSelects = ref<HTMLSelectElement[]>([])
const frequencies = new Map([[0, '关闭'], [1, '每小时'], [24, '每天'], [168, '每周']])

async function editSchedule(library: LibrarySource) {
  closeActions(library.id)
  scheduled.value = library.id
  scanHours.value = library.scanHours
  scheduleError.value = ''
  await nextTick()
  scheduleSelects.value[0]?.focus()
}

async function closeSchedule(id: number) {
  scheduled.value = undefined
  await nextTick()
  document.querySelector<HTMLButtonElement>(`[popovertarget="library-actions-${id}"]`)?.focus()
}

async function saveSchedule(id: number) {
  if (savingSchedule.value) return
  const editor = user.value
  const hours = scanHours.value
  savingSchedule.value = true
  scheduleError.value = ''
  try {
    const response = await fetch(`/api/libraries/${id}/scan-schedule`, {
      method: 'PUT',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify({scanHours: hours})
    })
    if (!response.ok) throw Error((await response.text()).trim() || '无法保存扫描频率')
    if (user.value !== editor) return
    libraries.value = libraries.value.map(source => source.id === id ? {...source, scanHours: hours} : source)
    await closeSchedule(id)
  } catch (error) {
    scheduleError.value = error instanceof Error ? error.message : '无法保存扫描频率'
  } finally {
    savingSchedule.value = false
  }
}

const removing = ref<LibrarySource>()
const deleting = ref(false)
const removeError = ref('')

async function removeLibrary() {
  const library = removing.value
  if (!library || deleting.value) return
  const owner = user.value
  deleting.value = true
  removeError.value = ''
  try {
    const response = await fetch('/api/libraries/'+library.id, {method:'DELETE'})
    if (!response.ok) throw Error(response.status === 404 ? '书库已移除' : '无法移除书库，请重试')
    if (user.value !== owner) return
    libraries.value = libraries.value.filter(source => source.id !== library.id)
    completedScan.value++
    removing.value = undefined
    await nextTick()
    document.getElementById('library-management-title')?.focus()
  } catch (e) {
    removeError.value = e instanceof Error ? e.message : '无法移除书库'
  } finally {
    deleting.value = false
  }
}

async function addLibrary() {
  if (saving.value) return
  error.value=''
  saving.value=true
  const origin = router.currentRoute.value
  const creator = user.value
  try {
    const response=await fetch('/api/libraries',{
      method:'POST',
      headers:{'Content-Type':'application/json'},
      body:JSON.stringify({name:name.value,path:path.value})
    })
    if(!response.ok) throw Error((await response.text()).trim() || '无法添加书库，请重试')
    const library: LibrarySource = await response.json()
    if (user.value !== creator) return
    libraries.value = [...libraries.value.filter(source => source.id !== library.id), library]
    if (router.currentRoute.value === origin) await router.push('/library/'+library.id)
  } catch(e) {
    error.value=e instanceof Error?e.message:'无法添加书库'
  } finally {
    saving.value=false
  }
}
</script>

<template>
<section class="wrap">
  <h1 id="library-management-title" tabindex="-1">管理书库</h1>
  <RouterLink v-if="user?.admin" to="/manage/duplicates">重复卷册</RouterLink>
  <ul class="lists"><li v-for="library in libraries" :key="library.id">
    <form v-if="editing===library.id" class="rename" @submit.prevent="saveName(library.id)">
      <input ref="nameInputs" v-model="draft" aria-label="新书库名称" required :disabled="renaming" @keydown.esc="closeRename()">
      <button :disabled="renaming || !draft.trim()">保存</button>
      <button type="button" :disabled="renaming" @click="closeRename()">取消</button>
      <span v-if="renameError" role="alert">{{renameError}}</span>
    </form>
    <form v-if="user?.admin && scheduled===library.id" class="rename" @submit.prevent="saveSchedule(library.id)">
      <label>定时扫描 <select aria-label="定时扫描" ref="scheduleSelects" v-model="scanHours" :disabled="savingSchedule">
        <option v-for="[hours, label] in frequencies" :key="hours" :value="hours">{{label}}</option>
      </select></label>
      <button :disabled="savingSchedule">保存</button>
      <button type="button" :disabled="savingSchedule" @click="closeSchedule(library.id)">取消</button>
      <span v-if="scheduleError" role="alert">{{scheduleError}}</span>
    </form>
    <RouterLink v-if="editing!==library.id" :to="'/library/'+library.id">{{library.name}}</RouterLink>
    <template v-if="user?.admin">
      <button v-show="editing!==library.id && scheduled!==library.id && removing?.id!==library.id" :popovertarget="`library-actions-${library.id}`"
        :aria-label="`${library.name}操作`" :style="{'anchor-name': `--library-${library.id}`}">操作</button>
      <div :id="`library-actions-${library.id}`" popover class="library-actions" :style="{'position-anchor': `--library-${library.id}`}"
        :aria-label="`${library.name}维护操作`">
        <button :disabled="renaming" @click="editName(library)">重命名</button>
        <button :disabled="savingSchedule" @click="editSchedule(library)">定时扫描</button>
        <button :disabled="scanning" @click="closeActions(library.id); scan(false, library.id, 'deep')">深度扫描</button>
        <button :disabled="scanning" @click="closeActions(library.id); scan(false, library.id, 'metadata')">刷新元数据</button>
        <button :disabled="scanning" @click="closeActions(library.id); scan(false, library.id, 'analysis')">分析书库</button>
        <label>导入卷册 <input type="file" multiple accept=".cbz,.zip,.cbr,.rar,.pdf,.epub" :disabled="!!importing" @change="closeActions(library.id); importVolume(library.id, $event)"></label>
        <button :disabled="scanning" @click="checkOffline(library.id)">检查离线卷册</button>
        <button v-if="library.id!==1" :disabled="deleting" @click="closeActions(library.id); removing=library; removeError=''">移除</button>
      </div>
    </template>
    <span v-if="importing===library.id" role="status">{{activeFile ? activeFile + "：" : ""}}{{uploadPercent === 100 ? '正在检查并入库…' : '正在上传…'}}
      <progress v-if="uploadPercent !== 100" :value="uploadPercent" max="100" aria-label="上传进度"/>
    </span>
    <button v-if="importing===library.id && uploadPercent !== 100" type="button" @click="cancelUpload">取消上传</button>
    <template v-if="resultLibrary===library.id">
      <div v-for="(result, index) in results" :key="index" role="status">
        <span>{{result.name ? result.name + '：' : ''}}{{result.message}}</span>
        <RouterLink v-if="result.id" :to="'/book/'+result.id">打开卷册</RouterLink>
      </div>
      <p v-if="skippedUploads" role="status">另有 {{skippedUploads}} 卷未上传</p>
      <button v-if="retryBatch && !importing" type="button" @click="retryUpload">重试未完成上传</button>
    </template>
    <div v-if="offline?.id===library.id">
      <span role="status">{{offline.message}}</span>
      <template v-if="offline.revision">
        <span>清理会删除这些卷册的进度、标签和书单记录。</span>
        <button @click="clearOffline(library.id, offline.revision)">确认清理</button>
        <button @click="offline=undefined">取消</button>
      </template>
    </div>
    <form v-if="removing?.id===library.id" class="rename" @submit.prevent="removeLibrary">
      <span>移除「{{library.name}}」？原文件会保留，再次添加将作为新书库。</span>
      <button :disabled="deleting">确认移除</button>
      <button type="button" :disabled="deleting" @click="removing=undefined">取消</button>
      <span v-if="removeError" role="alert">{{removeError}}</span>
    </form>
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

<style scoped>
.lists a, .library-form [role="alert"] { overflow-wrap:anywhere }
.lists li,.rename { display:flex;align-items:center;gap:.6rem;flex-wrap:wrap }
.rename input { min-width:0;max-width:100% }
 .library-actions { color:inherit;background:#303030;border:1px solid #535353;border-radius:6px;padding:5px; }
 .library-actions:popover-open { display:grid;gap:3px; }
 .library-actions button { text-align:start; }
 @supports (position-anchor: --library) {
   .library-actions { inset:auto;top:anchor(bottom);left:anchor(left);margin:4px 0;position-try-fallbacks:flip-inline,flip-block; }
 }
</style>
