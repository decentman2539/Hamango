<script setup lang="ts">
import ConfirmButton from './ConfirmButton.vue'
import LoadingIndicator from './LoadingIndicator.vue'
import AdminDialog from './AdminDialog.vue'
import RemovedBooks from './RemovedBooks.vue'
import ConcurrencyPanel from './ConcurrencyPanel.vue'
import LibraryCover from './LibraryCover.vue'
import {Plus, Folder, SlidersHorizontal, Pencil, Check, X, RefreshCw} from '@lucide/vue'
import {computed, nextTick, ref, watch} from 'vue'
import {useRouter} from 'vue-router'
import {useVolumeImport} from './volumeImport'
import {user} from './session'
import {completedScan, libraries, scan, scanning, type LibrarySource} from './library'

const router = useRouter()
const showConcurrency = ref(false)
const concurrencyTrigger = ref<HTMLButtonElement>()
const concurrencyPanel = ref<InstanceType<typeof ConcurrencyPanel>>()
function collapseConcurrency() {
  showConcurrency.value = false
  concurrencyTrigger.value?.focus()
}

// Multi-select state for contextual top action bar
const selectedIds = ref<string[]>([])
const viewingRemoved = ref(false)
const selectedLibraries = computed(() =>
  libraries.value.filter(l => selectedIds.value.includes(l.id))
)
const singleSelected = computed(() =>
  selectedLibraries.value.length === 1 ? selectedLibraries.value[0] : undefined
)
const allSelected = computed(() =>
  libraries.value.length > 0 && selectedIds.value.length === libraries.value.length
)

function toggleSelect(id: string) {
  if (selectedIds.value.includes(id)) {
    selectedIds.value = selectedIds.value.filter(x => x !== id)
  } else {
    selectedIds.value = [...selectedIds.value, id]
  }
}
function toggleSelectAll() {
  selectedIds.value = allSelected.value ? [] : libraries.value.map(l => l.id)
}
function clearSelection() {
  selectedIds.value = []
}

async function runBatchScan(kind?: 'deep' | 'metadata' | 'analysis') {
  for (const id of selectedIds.value) {
    await scan(false, id, kind)
  }
}

const autoCollectionsLabel = '整理合集'

// Add library modal + live path autocomplete
const showAddModal = ref(false)
const autoCollections = ref(false)
const name = ref('')
const path = ref('')
const error = ref('')
const saving = ref(false)
const pathSuggestions = ref<string[]>([])
const showSuggestions = ref(false)
let suggestTimer: ReturnType<typeof setTimeout> | undefined

async function fetchPathSuggestions(prefix: string) {
  try {
    const res = await fetch('/api/filesystem?prefix=' + encodeURIComponent(prefix || '/'))
    if (res.ok) {
      const dirs: string[] = await res.json()
      pathSuggestions.value = Array.isArray(dirs) ? dirs : []
    } else {
      pathSuggestions.value = []
    }
  } catch {
    pathSuggestions.value = []
  }
}

watch(path, (val) => {
  if (!showAddModal.value) return
  clearTimeout(suggestTimer)
  suggestTimer = setTimeout(() => {
    void fetchPathSuggestions(val)
  }, 120)
})

function openAddModal() {
  error.value = ''
  showAddModal.value = true
  void fetchPathSuggestions(path.value || '/')
}

function pickSuggestion(dir: string) {
  path.value = dir + '/'
  showSuggestions.value = true
  void fetchPathSuggestions(path.value)
}

function hideSuggestions() {
  window.setTimeout(() => { showSuggestions.value = false }, 160)
}

const {importing, results, activeFile, skippedUploads, retryBatch, retryUpload, resultLibrary, importVolume, uploadPercent, cancelUpload} = useVolumeImport()

const offline = ref<{id: string; message?: string; pending?: string; revision?: string}>()
async function checkOffline(id: string) {
  offline.value = {id, pending: '正在检查离线卷册'}
  try {
    const response = await fetch(`/api/libraries/${id}/offline`)
    if (offline.value?.id !== id) return
    if (!response.ok) throw Error((await response.text()).trim())
    const {count, revision} = await response.json()
    if (offline.value?.id === id) {
      offline.value = {id, message: count ? `发现 ${count} 卷离线` : '所有卷册均在线', revision: count ? revision : undefined}
    }
  } catch (cause) {
    if (offline.value?.id === id) offline.value = {id, message: cause instanceof Error ? cause.message : '无法检查离线卷册'}
  }
}

async function clearOffline(id: string, revision: string) {
  offline.value = {id, pending: '正在清理离线卷册'}
  try {
    const response = await fetch(`/api/libraries/${id}/offline`, {
      method: 'POST',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify(revision),
    })
    if (!response.ok) throw Error((await response.text()).trim())
    const result = await response.json()
    if (offline.value?.id === id) offline.value = {id, message: `已清理 ${result.count} 卷`}
  } catch (cause) {
    if (offline.value?.id === id) offline.value = {id, message: cause instanceof Error ? cause.message : '无法清理离线卷册'}
  }
}

// Rename
const editing = ref<string>()
const draft = ref('')
const renameError = ref('')
const renaming = ref(false)
const nameInputs = ref<HTMLInputElement[]>([])

let renameTrigger: HTMLButtonElement | undefined
function closeRename() {
  editing.value = undefined
  const trigger = renameTrigger
  nextTick(() => trigger?.focus())
  renameTrigger = undefined
}

async function editName(library: LibrarySource, event: Event) {
  if (renaming.value) return
  renameTrigger = event.currentTarget as HTMLButtonElement
  editing.value = library.id
  draft.value = library.name
  renameError.value = ''
  await nextTick()
  nameInputs.value[0]?.focus()
  nameInputs.value[0]?.select()
}

async function patchLibrary(id: string, change: {name: string} | {autoCollections: boolean}) {
  const editor = user.value
  const response = await fetch('/api/libraries/' + id, {
    method: 'PATCH',
    headers: {'Content-Type': 'application/json'},
    body: JSON.stringify(change),
  })
  if (!response.ok) throw Error((await response.text()).trim() || '无法保存书库配置，请重试')
  const updated: LibrarySource = await response.json()
  if (user.value !== editor) return false
  const saved = 'name' in change ? {name: updated.name} : {autoCollections: updated.autoCollections}
  libraries.value = libraries.value.map(source => source.id === id ? {...source, ...saved} : source)
  return true
}

async function saveName(id: string) {
  if (renaming.value) return
  renaming.value = true
  renameError.value = ''
  try {
    if (await patchLibrary(id, {name: draft.value})) closeRename()
  } catch (e) {
    renameError.value = e instanceof Error ? e.message : '无法保存书库名称'
  } finally {
    renaming.value = false
  }
}

const updatingCollections = ref(new Set<string>())
const collectionErrors = ref<Record<string, string>>({})
async function toggleCollections({id, autoCollections}: LibrarySource) {
  if (updatingCollections.value.has(id)) return
  updatingCollections.value.add(id)
  delete collectionErrors.value[id]
  try {
    await patchLibrary(id, {autoCollections: !autoCollections})
  } catch (e) {
    collectionErrors.value[id] = e instanceof Error ? e.message : `无法保存「${autoCollectionsLabel}」设置`
  } finally {
    updatingCollections.value.delete(id)
  }
}

// Schedule
const frequencies = new Map([[0, '关闭'], [1, '每小时'], [24, '每天'], [168, '每周']])
const scheduleErrors = ref<Record<string,string>>({})
const pendingHours = ref<Record<string,number>>({})

async function saveSchedule({id,scanHours}:LibrarySource, event:Event) {
  const select = event.currentTarget as HTMLSelectElement
  const hours = Number(select.value)
  if (id in pendingHours.value || hours === scanHours) return
  const editor = user.value
  pendingHours.value[id] = hours
  delete scheduleErrors.value[id]
  try {
    const response = await fetch(`/api/libraries/${id}/scan-schedule`, {
      method: 'PUT',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify({scanHours: hours}),
    })
    if (!response.ok) throw Error((await response.text()).trim() || '无法保存扫描频率')
    if (user.value !== editor) return
    libraries.value = libraries.value.map(source => source.id === id ? {...source, scanHours: hours} : source)
  } catch (e) {
    scheduleErrors.value[id] = e instanceof Error ? e.message : '无法保存扫描频率'
  } finally {
    delete pendingHours.value[id]
  }
}

// Remove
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
    const response = await fetch('/api/libraries/' + library.id, {method: 'DELETE'})
    if (!response.ok) throw Error(response.status === 404 ? '书库已移除' : '无法移除书库，请重试')
    if (user.value !== owner) return
    libraries.value = libraries.value.filter(source => source.id !== library.id)
    selectedIds.value = selectedIds.value.filter(id => id !== library.id)
    completedScan.value++
    removing.value = undefined
  } catch (e) {
    removeError.value = e instanceof Error ? e.message : '无法移除书库'
  } finally {
    deleting.value = false
  }
}

async function addLibrary() {
  if (saving.value) return
  error.value = ''
  saving.value = true
  const origin = router.currentRoute.value
  const creator = user.value
  try {
    const response = await fetch('/api/libraries', {
      method: 'POST',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify({name: name.value, path: path.value, autoCollections: autoCollections.value}),
    })
    if (!response.ok) throw Error((await response.text()).trim() || '无法添加书库，请重试')
    const library: LibrarySource = await response.json()
    if (user.value !== creator) return
    libraries.value = [...libraries.value.filter(source => source.id !== library.id), library]
    name.value = ''
    path.value = ''
    autoCollections.value = false
    showAddModal.value = false
    if (router.currentRoute.value === origin) await router.push('/library/' + library.id)
  } catch (e) {
    error.value = e instanceof Error ? e.message : '无法添加书库'
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <section class="wrap libs-page">
    <p v-if="!user?.admin">需要管理员权限</p>
    <template v-else>
      <div class="libs-toolbar" :class="{'batch-toolbar':selectedIds.length}">
        <div class="libs-left">
          <label v-if="libraries.length" class="select-all-toggle">
            <input type="checkbox" aria-label="全选书库" :checked="allSelected"
              :indeterminate="!!selectedIds.length && !allSelected" @change="toggleSelectAll">
            <span v-if="selectedIds.length">已选 <b>{{ selectedIds.length }}</b> 个书库</span>
            <span v-else>{{ libraries.length }} 个书库</span>
          </label>
          <span v-else class="libs-count">0 个书库</span>
          <button v-if="selectedIds.length" type="button" class="btn-xs" @click="clearSelection">取消</button>
        </div>
        <div v-if="selectedIds.length" class="batch-actions">
          <button type="button" class="btn-xs primary" :disabled="scanning" @click="runBatchScan()">扫描</button>
          <button type="button" class="btn-xs" :disabled="scanning" @click="runBatchScan('deep')">深度扫描</button>
          <button type="button" class="btn-xs" :disabled="scanning" @click="runBatchScan('metadata')">刷新元数据</button>
          <button type="button" class="btn-xs" :disabled="scanning" @click="runBatchScan('analysis')">分析书库</button>
          <button v-if="singleSelected" type="button" class="btn-xs" @click="checkOffline(singleSelected.id)">检查离线</button>
          <button v-if="singleSelected" type="button" class="btn-xs" @click="viewingRemoved=true">已移出</button>
          <label v-if="singleSelected" class="btn-xs upload-btn">
            导入卷册
            <input type="file" multiple accept=".cbz,.zip,.pdf,.epub" :disabled="!!importing" @change="importVolume(singleSelected.id, $event)" hidden>
          </label>
          <button v-if="singleSelected && !singleSelected.primary" type="button" class="btn-xs btn-danger" @click="removing = singleSelected; removeError = ''">移除</button>
        </div>
        <div v-else class="libs-toolbar-actions">
          <button ref="concurrencyTrigger" type="button" class="concurrency-toggle" :aria-expanded="showConcurrency"
            aria-controls="concurrency-panel" :disabled="concurrencyPanel?.busy" @click="showConcurrency = !showConcurrency">
            <SlidersHorizontal :size="15" aria-hidden="true"/>并发管理
          </button>
          <ConfirmButton class="primary" confirm="确认扫描" :disabled="scanning" @confirm="scan()">
            <RefreshCw :size="15" aria-hidden="true"/>{{ scanning ? '扫描中…' : '扫描全部' }}
          </ConfirmButton>
          <button type="button" class="primary" @click="openAddModal">
            <Plus :size="15" aria-hidden="true"/>
            添加书库
          </button>
        </div>
      </div>

      <ConcurrencyPanel v-if="showConcurrency" id="concurrency-panel" ref="concurrencyPanel" @dismiss="collapseConcurrency"/>

      <div class="lib-grid">
        <article
          v-for="lib in libraries"
          :key="lib.id"
          class="lib-card"
          :class="{selected: selectedIds.includes(lib.id)}"
          @click="toggleSelect(lib.id)"
        >
          <label class="lib-select" @click.stop>
            <input type="checkbox" class="lib-checkbox" :checked="selectedIds.includes(lib.id)"
              :aria-label="'选择 ' + lib.name" @change="toggleSelect(lib.id)">
          </label>
          <div class="lib-card-head">
            <LibraryCover :library="lib"/>
            <div class="lib-title-text">
              <div class="lib-title-row" @click.stop>
                <form v-if="editing === lib.id" class="rename" @submit.prevent="saveName(lib.id)"
                  @keydown.esc.stop.prevent="!renaming && closeRename()">
                  <input ref="nameInputs" v-model="draft" required aria-label="书库名称" :disabled="renaming"
                    :aria-invalid="!!renameError" @input="renameError=''">
                  <button type="submit" class="icon-btn primary" title="保存" aria-label="保存" :disabled="renaming || !draft.trim()">
                    <Check :size="17" aria-hidden="true"/>
                  </button>
                  <button type="button" class="icon-btn" title="取消" aria-label="取消" :disabled="renaming" @click="closeRename">
                    <X :size="17" aria-hidden="true"/>
                  </button>
                </form>
                <RouterLink v-else :to="'/library/' + lib.id" class="lib-name">{{ lib.name }}</RouterLink>
                <button v-show="editing !== lib.id" type="button" class="icon-btn" title="重命名" aria-label="重命名书库" @click="editName(lib, $event)">
                  <Pencil :size="15" aria-hidden="true"/>
                </button>
              </div>
              <label class="lib-schedule" @click.stop>定时扫描
                <select :value="pendingHours[lib.id] ?? lib.scanHours" :aria-label="lib.name+' 定时扫描频率'"
                  :disabled="lib.id in pendingHours" @change="saveSchedule(lib,$event)">
                  <option v-for="[hours, label] in frequencies" :key="hours" :value="hours">{{ label }}</option>
                </select>
              </label>
              <button type="button" class="collection-switch" role="switch"
                :aria-label="lib.name + ' ' + autoCollectionsLabel" :aria-checked="lib.autoCollections"
                :disabled="updatingCollections.has(lib.id)" @click.stop="toggleCollections(lib)">
                {{ autoCollectionsLabel }}
              </button>
            </div>
          </div>
          <span v-if="scheduleErrors[lib.id]" role="alert" class="sub-error">{{ scheduleErrors[lib.id] }}</span>
          <span v-if="collectionErrors[lib.id]" role="alert" class="sub-error">{{ collectionErrors[lib.id] }}</span>

          <span v-if="editing === lib.id && renameError" role="alert" class="sub-error">{{ renameError }}</span>

          <!-- Offline check status -->
          <div v-if="offline?.id === lib.id" class="lib-status-bar" @click.stop>
            <LoadingIndicator v-if="offline.pending" inline :label="offline.pending"/>
            <span v-else>{{ offline.message }}</span>
            <button v-if="offline.revision" type="button" class="btn-xs" @click="clearOffline(lib.id, offline.revision)">清理离线卷册</button>
          </div>

          <!-- Upload progress & results -->
          <div v-if="resultLibrary === lib.id && (importing || results.length)" class="lib-status-bar" @click.stop>
            <span v-if="importing">正在导入 {{ activeFile }} ({{ uploadPercent }}%)</span>
            <button v-if="importing" type="button" class="btn-xs" @click="cancelUpload">取消</button>
            <span v-else>{{ results.map(r => r.message).join('；') }}</span>
            <button v-if="!importing && retryBatch" type="button" class="btn-xs" @click="retryUpload()">重试{{ skippedUploads ? ` (${skippedUploads})` : '' }}</button>
          </div>
        </article>
      </div>
    </template>

    <!-- Add Library Modal with Directory Path Autocomplete -->
    <Teleport to="body">
      <AdminDialog v-if="showAddModal" title="添加书库" :busy="saving" @dismiss="showAddModal = false">
        <form @submit.prevent="addLibrary">
          <div class="modal-body form-stack">
            <label>
              <span>书库名称</span>
              <input autofocus required v-model="name" placeholder="例如：漫画收藏">
            </label>
            <label class="path-field">
              <span>服务器上的绝对目录</span>
              <input
                required
                v-model="path"
                autocomplete="off"
                placeholder="/books/comics"
                @focus="showSuggestions = true; fetchPathSuggestions(path || '/')"
                @blur="hideSuggestions"
              >
              <ul v-if="showSuggestions && pathSuggestions.length" class="path-suggestions" role="listbox">
                <li
                  v-for="dir in pathSuggestions"
                  :key="dir"
                  role="option"
                  @mousedown.prevent="pickSuggestion(dir)"
                >
                  <Folder :size="14" aria-hidden="true"/>
                  <span>{{ dir }}</span>
                </li>
              </ul>
            </label>
            <button type="button" class="collection-switch" role="switch" :aria-checked="autoCollections"
              :disabled="saving" @click="autoCollections = !autoCollections">{{ autoCollectionsLabel }}</button>
            <p v-if="error" role="alert" class="form-error">{{ error }}</p>
          </div>
          <div class="modal-footer">
            <button type="button" :disabled="saving" @click="showAddModal = false">取消</button>
            <button type="submit" class="primary" :disabled="saving">{{ saving ? '添加中…' : '添加并扫描' }}</button>
          </div>
        </form>
      </AdminDialog>
    </Teleport>

    <!-- Remove Confirmation Modal -->
    <Teleport to="body">
      <RemovedBooks v-if="viewingRemoved && singleSelected" :library="singleSelected" @dismiss="viewingRemoved=false"/>
      <AdminDialog v-if="removing" title="移除书库" :busy="deleting" @dismiss="removing = undefined">
        <div>
          <div class="modal-body">
            <p class="confirm-text">确定移除书库 <strong>{{ removing.name }}</strong>？仅移除索引记录，不会删除服务器上的原文件。</p>
            <p v-if="removeError" role="alert" class="form-error">{{ removeError }}</p>
          </div>
          <div class="modal-footer">
            <button type="button" :disabled="deleting" @click="removing = undefined">取消</button>
            <button type="button" class="btn-danger" :disabled="deleting" @click="removeLibrary">{{ deleting ? '移除中…' : '确认移除' }}</button>
          </div>
        </div>
      </AdminDialog>
    </Teleport>
  </section>
</template>

<style scoped>
.libs-toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  justify-content: space-between;
  gap: 8px 12px;
  margin-bottom: 16px;
  min-height: 44px;
}

.libs-left, .batch-actions, .libs-toolbar-actions { min-height:44px; }
.batch-toolbar .select-all-toggle { color:var(--accent); }

.batch-actions,
.libs-left,
.libs-toolbar-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.select-all-toggle {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 13.5px;
  color: var(--text-secondary);
  cursor: pointer;
}
.select-all-toggle input,
.lib-checkbox {
  width: 16px;
  height: 16px;
  margin: 0;
  accent-color: var(--accent);
  cursor: pointer;
}
.select-all-toggle b {
  color: var(--accent-hover);
}

.libs-count {
  font-size: 13.5px;
  color: var(--text-secondary);
}

.lib-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 320px), 1fr));
  gap: 14px;
}

.lib-card {
  position:relative;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 16px;
  background: var(--bg-surface);
  border: 1px solid var(--border-subtle);
  border-radius: var(--radius-md);
  cursor: pointer;
  transition: border-color 0.18s var(--ease-out), background-color 0.18s var(--ease-out), box-shadow 0.18s var(--ease-out);
}
.lib-card:hover {
  border-color: var(--border-strong);
  background: var(--bg-elevated);
}
.lib-card.selected {
  border-color: var(--accent);
  background: rgba(245, 166, 35, 0.06);
  box-shadow: 0 0 0 1px rgba(245, 166, 35, 0.25);
}

.lib-select {position:absolute; top:4px; right:4px; width:36px; height:36px; display:grid; place-items:center; cursor:pointer}
@media (hover:hover) and (pointer:fine) {
  .lib-select {opacity:0; transition:opacity .15s}
  .lib-card:is(:hover,:focus-within,.selected) .lib-select, .libs-page:has(.lib-card.selected) .lib-select {opacity:1}
}
.lib-card-head {display:flex; align-items:center; gap:14px}
.lib-title-text {
  flex:1;
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.lib-name {
  font-size: 15.5px;
  font-weight: 600;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.lib-name:hover {
  color: var(--accent-hover);
}

.lib-title-row { padding-right:24px; display:flex; align-items:center; gap:4px; min-width:0; }
.lib-title-row button { flex:none; }
.lib-schedule, .lib-title-text .collection-switch {
  display:flex; align-items:center; justify-content:flex-start; align-self:flex-start;
  gap:12px; min-height:30px; padding:0; color:var(--text-primary); font-size:14px; font-weight:500;
}
.lib-schedule select {width:auto; min-width:84px; padding:4px 7px; font-size:13px; cursor:pointer}
.lib-schedule select:disabled {cursor:wait}
button.collection-switch {
  justify-content: space-between;
  padding: 4px 0;
  color: var(--text-secondary);
  font-size: 13px;
  font-weight: 400;
  background: transparent;
  border: none;
}
.collection-switch::after {
  content: '';
  width: 32px;
  height: 18px;
  border-radius: 10px;
  background: radial-gradient(circle at 9px 50%, #fff 6px, transparent 7px) var(--text-muted);
}
.collection-switch[aria-checked="true"]::after {
  background: radial-gradient(circle at 23px 50%, #fff 6px, transparent 7px) var(--accent);
}

.btn-xs {
  display: inline-flex;
  align-items: center;
  padding: 5px 10px;
  font-size: 12.5px;
  border-radius: 6px;
}

.upload-btn {
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  color: var(--text-primary);
  font-weight: 500;
  cursor: pointer;
}
.upload-btn:hover {
  background: var(--bg-hover);
  border-color: var(--border-strong);
}

.rename {display:flex; flex:1; align-items:center; gap:4px; min-width:0}
.rename input {flex:1; min-width:0; width:0; height:28px; padding:0 6px; font-size:15px; font-weight:600}
.rename button.primary {box-shadow:none}
.concurrency-toggle[aria-expanded=true] {
  background:var(--accent-soft);
  border-color:var(--brand);
  color:var(--accent-hover);
}

.sub-error {
  width: 100%;
  font-size: 12px;
  color: var(--danger);
}

.lib-status-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--radius-sm);
  background: rgba(255, 255, 255, 0.04);
  font-size: 12.5px;
  color: var(--text-secondary);
}

/* Path Autocomplete */
.path-field {
  position: relative;
}

.path-suggestions {
  position: relative;
  left: 0;
  right: 0;
  max-height: 180px;
  overflow-y: auto;
  margin: 0;
  padding: 4px;
  list-style: none;
  background: var(--bg-elevated);
  border: 1px solid var(--border-strong);
  border-radius: var(--radius-sm);
  box-shadow: var(--shadow-lg);
  z-index: 100;
}

.path-suggestions li {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 7px 10px;
  border-radius: 5px;
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 12.5px;
  color: var(--text-primary);
  cursor: pointer;
}
.path-suggestions li:hover {
  background: var(--bg-hover);
  color: var(--accent-hover);
}

.modal-body {
  padding: 18px;
}

.form-stack {
  display: grid;
  gap: 14px;
}
.form-stack label {
  display: grid;
  gap: 6px;
  font-size: 13px;
  color: var(--text-secondary);
}
.form-stack input {
  width: 100%;
}

.form-error {
  margin: 0;
  font-size: 13px;
  color: var(--danger);
}

.confirm-text {
  margin: 0;
  font-size: 14px;
  line-height: 1.6;
}

.modal-footer {
  display: flex;
  justify-content: flex-end;
  gap: 10px;
  padding: 12px 18px;
  border-top: 1px solid var(--border-subtle);
}

.btn-danger {
  background: rgba(239, 68, 68, 0.16);
  border-color: rgba(239, 68, 68, 0.35);
  color: var(--error);
}
.btn-danger:hover:not(:disabled) {
  background: rgba(239, 68, 68, 0.28);
  border-color: rgba(239, 68, 68, 0.5);
  color: var(--text-primary);
}

@media (max-width: 600px) {
  .lib-grid {grid-template-columns:minmax(0,1fr)}
  .libs-toolbar {gap:4px; margin-bottom:12px}
  .libs-left {min-height:32px}
  .libs-toolbar-actions {display:grid; width:100%; grid-template-columns:repeat(3, minmax(0,1fr)); gap:6px}
  .libs-toolbar-actions button {font-size:13px; padding:10px 2px; gap:4px}
}
@media (max-width: 340px) {
  .libs-toolbar-actions :deep(svg) {display:none}
}
</style>
