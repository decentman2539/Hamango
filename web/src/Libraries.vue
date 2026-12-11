<script setup lang="ts">
import {computed, nextTick, ref, watch} from 'vue'
import {useRouter} from 'vue-router'
import {useVolumeImport} from './volumeImport'
import {user} from './session'
import {completedScan, libraries, scan, scanning, type LibrarySource} from './library'

const router = useRouter()

// Multi-select state for contextual top action bar
const selectedIds = ref<number[]>([])
const selectedLibraries = computed(() =>
  libraries.value.filter(l => selectedIds.value.includes(l.id))
)
const singleSelected = computed(() =>
  selectedLibraries.value.length === 1 ? selectedLibraries.value[0] : undefined
)
const allSelected = computed(() =>
  libraries.value.length > 0 && selectedIds.value.length === libraries.value.length
)

function toggleSelect(id: number) {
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

// Add library modal + live path autocomplete
const showAddModal = ref(false)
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

const offline = ref<{id: number; message: string; revision?: string}>()
async function checkOffline(id: number) {
  offline.value = {id, message: '正在检查离线卷册…'}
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

async function clearOffline(id: number, revision: string) {
  offline.value = {id, message: '正在清理离线卷册…'}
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
const editing = ref<number>()
const draft = ref('')
const renameError = ref('')
const renaming = ref(false)
const nameInputs = ref<HTMLInputElement[]>([])

async function editName(library: LibrarySource) {
  editing.value = library.id
  draft.value = library.name
  renameError.value = ''
  await nextTick()
  nameInputs.value[0]?.select()
}

async function saveName(id: number) {
  if (renaming.value) return
  const editor = user.value
  renaming.value = true
  renameError.value = ''
  try {
    const response = await fetch('/api/libraries/' + id, {
      method: 'PATCH',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify({name: draft.value}),
    })
    if (!response.ok) throw Error((await response.text()).trim() || '无法保存书库名称，请重试')
    const updated = await response.json()
    if (user.value !== editor) return
    libraries.value = libraries.value.map(source => source.id === id ? updated : source)
    editing.value = undefined
  } catch (e) {
    renameError.value = e instanceof Error ? e.message : '无法保存书库名称'
  } finally {
    renaming.value = false
  }
}

// Schedule
const scheduled = ref<number>()
const scanHours = ref(0)
const scheduleError = ref('')
const savingSchedule = ref(false)
const frequencies = new Map([[0, '关闭'], [1, '每小时'], [24, '每天'], [168, '每周']])

function editSchedule(library: LibrarySource) {
  scheduled.value = library.id
  scanHours.value = library.scanHours
  scheduleError.value = ''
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
      body: JSON.stringify({scanHours: hours}),
    })
    if (!response.ok) throw Error((await response.text()).trim() || '无法保存扫描频率')
    if (user.value !== editor) return
    libraries.value = libraries.value.map(source => source.id === id ? {...source, scanHours: hours} : source)
    scheduled.value = undefined
  } catch (e) {
    scheduleError.value = e instanceof Error ? e.message : '无法保存扫描频率'
  } finally {
    savingSchedule.value = false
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
      body: JSON.stringify({name: name.value, path: path.value}),
    })
    if (!response.ok) throw Error((await response.text()).trim() || '无法添加书库，请重试')
    const library: LibrarySource = await response.json()
    if (user.value !== creator) return
    libraries.value = [...libraries.value.filter(source => source.id !== library.id), library]
    name.value = ''
    path.value = ''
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
      <!-- Contextual Batch Action Bar (when 1+ libraries selected) -->
      <div v-if="selectedIds.length" class="batch-toolbar">
        <div class="batch-left">
          <label class="select-all-toggle">
            <input type="checkbox" :checked="allSelected" @change="toggleSelectAll">
            <span>已选 <b>{{ selectedIds.length }}</b> 个书库</span>
          </label>
          <button type="button" class="btn-xs" @click="clearSelection">取消</button>
        </div>
        <div class="batch-actions">
          <button type="button" class="btn-xs primary" :disabled="scanning" @click="runBatchScan()">扫描</button>
          <button type="button" class="btn-xs" :disabled="scanning" @click="runBatchScan('deep')">深度扫描</button>
          <button type="button" class="btn-xs" :disabled="scanning" @click="runBatchScan('metadata')">刷新元数据</button>
          <button type="button" class="btn-xs" :disabled="scanning" @click="runBatchScan('analysis')">分析书库</button>
          <button v-if="singleSelected" type="button" class="btn-xs" @click="checkOffline(singleSelected.id)">检查离线</button>
          <label v-if="singleSelected" class="btn-xs upload-btn">
            导入卷册
            <input type="file" multiple accept=".cbz,.zip,.pdf,.epub" :disabled="!!importing" @change="importVolume(singleSelected.id, $event)" hidden>
          </label>
          <button v-if="singleSelected && libraries.length > 1" type="button" class="btn-xs btn-danger" @click="removing = singleSelected; removeError = ''">移除</button>
        </div>
      </div>

      <!-- Default Top Toolbar -->
      <div v-else class="libs-toolbar">
        <div class="libs-left">
          <label v-if="libraries.length" class="select-all-toggle">
            <input type="checkbox" :checked="allSelected" @change="toggleSelectAll">
            <span>{{ libraries.length }} 个书库</span>
          </label>
          <span v-else class="libs-count">0 个书库</span>
        </div>
        <div class="libs-toolbar-actions">
          <RouterLink to="/manage/duplicates" class="btn-secondary">重复卷册</RouterLink>
          <button type="button" :disabled="scanning" @click="scan()">
            {{ scanning ? '扫描中…' : '扫描全部' }}
          </button>
          <button type="button" class="primary" @click="openAddModal">
            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"><path d="M12 5v14M5 12h14"/></svg>
            添加书库
          </button>
        </div>
      </div>

      <!-- Clean, Minimal Selectable Library Cards -->
      <div class="lib-grid">
        <article
          v-for="lib in libraries"
          :key="lib.id"
          class="lib-card"
          :class="{selected: selectedIds.includes(lib.id)}"
          @click="toggleSelect(lib.id)"
        >
          <div class="lib-card-head">
            <div class="lib-title-group">
              <input
                type="checkbox"
                class="lib-checkbox"
                :checked="selectedIds.includes(lib.id)"
                :aria-label="'选择 ' + lib.name"
                @click.stop
                @change="toggleSelect(lib.id)"
              >
              <span class="lib-icon" aria-hidden="true">
                <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"/></svg>
              </span>
              <div class="lib-title-text">
                <RouterLink :to="'/library/' + lib.id" class="lib-name" @click.stop>{{ lib.name }}</RouterLink>
                <span class="lib-schedule-tag">定时扫描：{{ frequencies.get(lib.scanHours) || '关闭' }}</span>
              </div>
            </div>
            <div class="lib-head-icons" @click.stop>
              <button type="button" class="icon-btn" title="重命名" aria-label="重命名书库" @click="editName(lib)">
                <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M17 3a2.85 2.83 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5Z"/></svg>
              </button>
              <button type="button" class="icon-btn" title="定时扫描" aria-label="设置定时扫描" @click="editSchedule(lib)">
                <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"/><polyline points="12 6 12 12 16 14"/></svg>
              </button>
            </div>
          </div>

          <!-- Inline rename form -->
          <form v-if="editing === lib.id" class="inline-subform" @click.stop @submit.prevent="saveName(lib.id)">
            <input ref="nameInputs" v-model="draft" required aria-label="书库名称" placeholder="书库名称">
            <button type="submit" class="primary btn-xs" :disabled="renaming">保存</button>
            <button type="button" class="btn-xs" :disabled="renaming" @click="editing = undefined">取消</button>
            <span v-if="renameError" role="alert" class="sub-error">{{ renameError }}</span>
          </form>

          <!-- Inline schedule form -->
          <form v-if="scheduled === lib.id" class="inline-subform" @click.stop @submit.prevent="saveSchedule(lib.id)">
            <select v-model.number="scanHours" aria-label="定时扫描频率">
              <option v-for="[hours, label] in frequencies" :key="hours" :value="hours">{{ label }}</option>
            </select>
            <button type="submit" class="primary btn-xs" :disabled="savingSchedule">保存</button>
            <button type="button" class="btn-xs" :disabled="savingSchedule" @click="scheduled = undefined">取消</button>
            <span v-if="scheduleError" role="alert" class="sub-error">{{ scheduleError }}</span>
          </form>

          <!-- Offline check status -->
          <div v-if="offline?.id === lib.id" class="lib-status-bar" @click.stop>
            <span>{{ offline.message }}</span>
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
      <div v-if="showAddModal" class="modal-backdrop" role="dialog" aria-modal="true" aria-label="添加书库" @click.self="showAddModal = false">
        <form class="modal-dialog" @submit.prevent="addLibrary">
          <div class="modal-header">
            <h2>添加书库</h2>
            <button type="button" class="modal-close" aria-label="关闭" @click="showAddModal = false">×</button>
          </div>
          <div class="modal-body form-stack">
            <label>
              <span>书库名称</span>
              <input required v-model="name" placeholder="例如：漫画收藏">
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
                  <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"/></svg>
                  <span>{{ dir }}</span>
                </li>
              </ul>
            </label>
            <p v-if="error" role="alert" class="form-error">{{ error }}</p>
          </div>
          <div class="modal-footer">
            <button type="button" :disabled="saving" @click="showAddModal = false">取消</button>
            <button type="submit" class="primary" :disabled="saving">{{ saving ? '添加中…' : '添加并扫描' }}</button>
          </div>
        </form>
      </div>
    </Teleport>

    <!-- Remove Confirmation Modal -->
    <Teleport to="body">
      <div v-if="removing" class="modal-backdrop" role="dialog" aria-modal="true" aria-label="移除书库" @click.self="removing = undefined">
        <div class="modal-dialog">
          <div class="modal-header">
            <h2>移除书库</h2>
            <button type="button" class="modal-close" aria-label="关闭" @click="removing = undefined">×</button>
          </div>
          <div class="modal-body">
            <p class="confirm-text">确定移除书库 <strong>{{ removing.name }}</strong>？仅移除索引记录，不会删除服务器上的原文件。</p>
            <p v-if="removeError" role="alert" class="form-error">{{ removeError }}</p>
          </div>
          <div class="modal-footer">
            <button type="button" :disabled="deleting" @click="removing = undefined">取消</button>
            <button type="button" class="btn-danger" :disabled="deleting" @click="removeLibrary">{{ deleting ? '移除中…' : '确认移除' }}</button>
          </div>
        </div>
      </div>
    </Teleport>
  </section>
</template>

<style scoped>
.libs-toolbar,
.batch-toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 16px;
  min-height: 44px;
}

.batch-toolbar {
  padding: 8px 14px;
  border-radius: var(--radius-md);
  background: rgba(245, 166, 35, 0.1);
  border: 1px solid rgba(245, 166, 35, 0.3);
  animation: slideDownFade 0.18s var(--ease-out);
}

.batch-left,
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

.btn-secondary {
  display: inline-flex;
  align-items: center;
  padding: 8px 14px;
  border-radius: var(--radius-sm);
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  color: var(--text-primary);
  font-size: 14px;
  font-weight: 500;
}
.btn-secondary:hover {
  background: var(--bg-hover);
  border-color: var(--border-strong);
  color: var(--text-primary);
}

.lib-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(300px, 1fr));
  gap: 14px;
}

.lib-card {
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

.lib-card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.lib-title-group {
  display: flex;
  align-items: center;
  gap: 11px;
  min-width: 0;
}

.lib-icon {
  display: inline-grid;
  place-items: center;
  width: 36px;
  height: 36px;
  border-radius: 9px;
  background: var(--accent-soft);
  color: var(--accent-hover);
  flex-shrink: 0;
}

.lib-title-text {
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

.lib-schedule-tag {
  font-size: 12px;
  color: var(--text-muted);
}

.lib-head-icons {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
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

.inline-subform {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  border-radius: var(--radius-sm);
  background: rgba(255, 255, 255, 0.03);
  border: 1px solid var(--border-subtle);
}
.inline-subform input,
.inline-subform select {
  flex: 1 1 140px;
  width: auto;
  padding: 5px 10px;
  font-size: 13px;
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
  position: absolute;
  top: calc(100% + 4px);
  left: 0;
  right: 0;
  max-height: 180px;
  overflow-y: auto;
  margin: 0;
  padding: 4px;
  list-style: none;
  background: #1f2430;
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

/* Modal */
.modal-backdrop {
  position: fixed;
  inset: 0;
  z-index: 90;
  background: rgba(0, 0, 0, 0.65);
  backdrop-filter: blur(6px);
  display: grid;
  place-items: center;
  padding: 20px;
}

.modal-dialog {
  width: min(460px, 100%);
  background: var(--bg-surface);
  border: 1px solid var(--border-strong);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-lg);
  overflow: visible;
}

.modal-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 14px 18px;
  border-bottom: 1px solid var(--border-subtle);
}
.modal-header h2 {
  margin: 0;
  font-size: 15.5px;
}
.modal-close {
  width: 28px;
  height: 28px;
  padding: 0;
  border: 0;
  border-radius: 999px;
  background: transparent;
  color: var(--text-secondary);
  font-size: 19px;
}
.modal-close:hover {
  background: var(--bg-hover);
  color: var(--text-primary);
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
  color: #fca5a5;
}
.btn-danger:hover:not(:disabled) {
  background: rgba(239, 68, 68, 0.28);
  border-color: rgba(239, 68, 68, 0.5);
  color: #ffffff;
}

@media (max-width: 600px) {
  .lib-grid {
    grid-template-columns: 1fr;
  }
}
</style>
