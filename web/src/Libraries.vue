<script setup lang="ts">
import {enterPanel, useDismissOutside} from './dismissOutside'
import ConfirmButton from './ConfirmButton.vue'
import LoadingIndicator from './LoadingIndicator.vue'
import AdminDialog from './AdminDialog.vue'
import RemovedBooks from './RemovedBooks.vue'
import ConcurrencyPanel from './ConcurrencyPanel.vue'
import PreviewStoragePanel from './PreviewStoragePanel.vue'
import LibraryCover from './LibraryCover.vue'
import LibrarySchedule from './LibrarySchedule.vue'
import LibrarySettingsPanel from './LibrarySettingsPanel.vue'
import {Plus, Folder, Layers, ScanSearch, SlidersHorizontal, Pencil, Check, X, RefreshCw, Clock3, HardDrive} from '@lucide/vue'
import {computed, nextTick, ref, watch} from 'vue'
import {useRouter} from 'vue-router'
import {useVolumeImport} from './volumeImport'
import {user} from './session'
import {completedScan, libraries, libraryPath, scan, scanning, trackLibraryScan, type LibrarySource, type MaintenanceKind} from './library'

const router = useRouter()
type SettingsPanel = 'schedule' | 'concurrency' | 'cache' | 'add'
const expanded = ref<SettingsPanel>()
const addTrigger = ref<HTMLButtonElement>()
const scheduleTrigger = ref<HTMLButtonElement>()
const schedulePanel = ref<InstanceType<typeof LibrarySchedule>>()
const concurrencyTrigger = ref<HTMLButtonElement>()
const concurrencyPanel = ref<InstanceType<typeof ConcurrencyPanel>>()
const concurrencyMounted = ref(false)
const cacheTrigger = ref<HTMLButtonElement>()
const cachePanel = ref<InstanceType<typeof PreviewStoragePanel>>()
const cacheMounted = ref(false)
const savingPanel = computed(() => saving.value || schedulePanel.value?.busy || concurrencyPanel.value?.busy || cachePanel.value?.busy)

const triggers = {schedule:scheduleTrigger, concurrency:concurrencyTrigger, cache:cacheTrigger, add:addTrigger}
useDismissOutside(() => !!expanded.value, () => {
  const trigger = expanded.value && triggers[expanded.value].value
  return [trigger, document.getElementById(trigger?.getAttribute('aria-controls') || '')]
}, () => { expanded.value = undefined })

function collapsePanel() {
  const panel = expanded.value
  if (!panel || savingPanel.value) return
  if (panel === 'schedule') schedulePanel.value?.reset()
  else if (panel === 'concurrency') concurrencyMounted.value = false
  else if (panel === 'cache') cacheMounted.value = false
  else resetAdd()
  triggers[panel].value?.focus({preventScroll:true})
  expanded.value = undefined
}

function togglePanel(next: SettingsPanel) {
  if (savingPanel.value) return
  if (expanded.value === next) return collapsePanel()
  if (next === 'schedule' && schedulePanel.value?.loadError) return schedulePanel.value.load()
  // Switching tools hides the other draft; explicitly closing discards it.
  if (next === 'concurrency') concurrencyMounted.value = true
  if (next === 'cache') cacheMounted.value = true
  expanded.value = next
}

// Multi-select state for contextual top action bar
const selectedIds = ref<string[]>([])
const concurrencyExpanded = computed(() => expanded.value === 'concurrency' && !selectedIds.value.length)
const cacheExpanded = computed(() => expanded.value === 'cache' && !selectedIds.value.length)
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

async function runBatchScan(kind?: MaintenanceKind) {
  for (const id of selectedIds.value) {
    await scan(false, id, kind)
  }
}

const imageHint = '首次开启会全量扫描本库正文页，保存索引和缩略图，需额外磁盘空间。之后随扫描增量更新，关闭后保留已有索引。'
const features = [
  {key:'autoCollections', label:'整理合集', icon:Layers, hint:'自动匹配相关作品和版本'},
  {key:'imageSearch', label:'以图搜漫', icon:ScanSearch, hint:imageHint},
] as const
type Feature = typeof features[number]['key']

// Add library and suggest directories only while editing the path.
const options = ref({autoCollections:false, imageSearch:false})
const name = ref('')
const path = ref('')
const error = ref('')
const saving = ref(false)
const pathSuggestions = ref<string[]>([])
const editingPath = ref(false)
watch([path, editingPath], ([prefix, focused], _, cleanup) => {
  pathSuggestions.value = []
  if (!focused) return
  const request = new AbortController()
  const timer = setTimeout(async () => {
    try {
      const res = await fetch('/api/filesystem?prefix=' + encodeURIComponent(prefix || '/'), {signal:request.signal})
      if (!res.ok) return
      const dirs: string[] = await res.json()
      if (!request.signal.aborted && Array.isArray(dirs)) pathSuggestions.value = dirs
    } catch { /* A path can always be entered directly. */ }
  }, 120)
  cleanup(() => {clearTimeout(timer); request.abort()})
})

function resetAdd() {
  name.value = ''
  path.value = ''
  options.value = {autoCollections:false, imageSearch:false}
  error.value = ''
  editingPath.value = false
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
useDismissOutside(() => !!editing.value, () => [nameInputs.value[0]?.form], () => {
  editing.value = undefined
  renameTrigger = undefined
})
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

async function patchLibrary<K extends Feature | 'name'>(id:string, key:K, value:LibrarySource[K]) {
  const editor = user.value
  const response = await fetch('/api/libraries/' + id, {
    method: 'PATCH',
    headers: {'Content-Type': 'application/json'},
    body: JSON.stringify({[key]:value}),
  })
  if (!response.ok) throw Error((await response.text()).trim() || '无法保存书库配置，请重试')
  const updated: LibrarySource = await response.json()
  if (user.value !== editor) return false
  libraries.value = libraries.value.map(source => source.id === id ? {...source, [key]: updated[key]} : source)
  return true
}

async function saveName(id: string) {
  if (renaming.value) return
  renaming.value = true
  renameError.value = ''
  try {
    if (await patchLibrary(id, 'name', draft.value) && editing.value === id) closeRename()
  } catch (e) {
    renameError.value = e instanceof Error ? e.message : '无法保存书库名称'
  } finally {
    renaming.value = false
  }
}

const updating = ref(new Set<string>())
const featureErrors = ref<Record<string, string>>({})
async function toggleFeature(lib: LibrarySource, key: Feature) {
  const {id} = lib
  if (updating.value.has(id)) return
  updating.value.add(id)
  delete featureErrors.value[id]
  try {
    await patchLibrary(id, key, !lib[key])
  } catch (e) {
    featureErrors.value[id] = e instanceof Error ? e.message : '无法保存书库设置'
  } finally {
    updating.value.delete(id)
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
      body: JSON.stringify({name: name.value, path: path.value, ...options.value}),
    })
    if (!response.ok) {
      error.value = (response.status < 500 && (await response.text()).trim()) || '无法添加书库，请重试'
      return
    }
    const library: LibrarySource = await response.json()
    if (user.value !== creator) return
    libraries.value = [...libraries.value.filter(source => source.id !== library.id), library]
    const job = Number(response.headers.get('X-Scan-Job-Id'))
    trackLibraryScan(library.id, job)
    resetAdd()
    expanded.value = undefined
    if (router.currentRoute.value === origin) await router.push(libraryPath(library.id))
  } catch {
    error.value = '无法确认添加结果，请刷新书库列表后重试'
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
          <button type="button" class="btn-xs primary" :disabled="scanning" @click="runBatchScan()">增量扫描</button>
          <button type="button" class="btn-xs" :disabled="scanning" title="核对本库全部漫画，补齐缺失的搜图索引" @click="runBatchScan('full')">全量扫描</button>
          <button type="button" class="btn-xs" :disabled="scanning" @click="runBatchScan('deep')">深度扫描</button>
          <button type="button" class="btn-xs" :disabled="scanning" @click="runBatchScan('metadata')">刷新元数据</button>
          <button type="button" class="btn-xs" :disabled="scanning" @click="runBatchScan('analysis')">分析书库</button>
          <button v-if="singleSelected" type="button" class="btn-xs" :disabled="!!offline?.pending" @click="checkOffline(singleSelected.id)">检查离线</button>
          <button v-if="singleSelected" type="button" class="btn-xs" @click="viewingRemoved=true">已移出</button>
          <label v-if="singleSelected" class="btn-xs upload-btn">
            导入卷册
            <input type="file" multiple accept=".cbz,.zip,.pdf,.epub" :disabled="!!importing" @change="importVolume(singleSelected.id, $event)" hidden>
          </label>
          <button v-if="singleSelected && !singleSelected.primary" type="button" class="btn-xs btn-danger" @click="removing = singleSelected; removeError = ''">移除</button>
        </div>
        <div v-show="!selectedIds.length" class="libs-toolbar-actions" @keydown.tab="enterPanel" @keydown.esc="collapsePanel">
          <button ref="scheduleTrigger" type="button" class="schedule-toggle" :aria-expanded="expanded === 'schedule'"
            aria-controls="schedule-panel" :disabled="savingPanel || !schedulePanel?.ready"
            :aria-label="'定时扫描 ' + (schedulePanel?.summary || '')" :title="schedulePanel?.loadError || schedulePanel?.summary"
            @click="togglePanel('schedule')">
            <span><Clock3 :size="15" aria-hidden="true"/>定时扫描</span>
            <span class="plan" :class="{failed:schedulePanel?.loadError}">{{ schedulePanel?.compact || '读取中…' }}</span>
          </button>
          <button ref="concurrencyTrigger" type="button" :aria-expanded="concurrencyExpanded"
            aria-controls="concurrency-panel" :disabled="savingPanel" @click="togglePanel('concurrency')">
            <SlidersHorizontal :size="15" aria-hidden="true"/>并发管理
          </button>
          <button ref="cacheTrigger" type="button" :aria-expanded="cacheExpanded" aria-controls="cache-panel"
            :disabled="savingPanel" @click="togglePanel('cache')">
            <HardDrive :size="15" aria-hidden="true"/>缓存管理
          </button>
          <ConfirmButton class="primary" confirm="确认扫描" :disabled="scanning" @confirm="scan()">
            <RefreshCw :size="15" aria-hidden="true"/>{{ scanning ? '扫描中…' : '扫描全部' }}
          </ConfirmButton>
          <button type="button" class="primary" ref="addTrigger" :aria-expanded="expanded === 'add'"
            aria-controls="add-panel" :disabled="savingPanel" @click="togglePanel('add')">
            <Plus :size="15" aria-hidden="true"/>
            添加书库
          </button>
        </div>
      </div>

      <LibrarySchedule id="schedule-panel" ref="schedulePanel" :expanded="expanded === 'schedule' && !selectedIds.length" @dismiss="collapsePanel"/>
      <ConcurrencyPanel v-if="concurrencyMounted" v-show="concurrencyExpanded" :expanded="concurrencyExpanded"
        id="concurrency-panel" ref="concurrencyPanel" @dismiss="collapsePanel"/>
      <PreviewStoragePanel v-if="cacheMounted" v-show="cacheExpanded" :expanded="cacheExpanded"
        id="cache-panel" ref="cachePanel" @dismiss="collapsePanel"/>
      <LibrarySettingsPanel v-if="expanded === 'add' && !selectedIds.length" id="add-panel" label="添加书库"
        :busy="saving" :saved="false" action="添加并扫描" pending="添加中…" @dismiss="collapsePanel" @save="addLibrary">
        <template #summary>
          <Folder :size="17" aria-hidden="true"/>
          <strong>添加书库</strong>
        </template>
        <div class="add-fields" @input="error = ''">
          <label>书库名称
            <input required v-model="name" :readonly="saving" placeholder="例如：漫画收藏">
          </label>
          <label>服务器上的绝对目录
            <input required v-model="path" :readonly="saving" autocomplete="off" placeholder="/books/comics"
              list="library-folders" @focus="editingPath = true" @blur="editingPath = false">
          </label>
          <datalist id="library-folders">
            <option v-for="dir in pathSuggestions" :key="dir" :value="dir + '/'"/>
          </datalist>
          <button v-for="item in features" :key="item.key" type="button" class="feature-switch" role="switch"
            :aria-checked="options[item.key]" :title="item.hint" :disabled="saving"
            @click="options[item.key] = !options[item.key]">{{ item.label }}</button>
        </div>
        <p v-if="error" role="alert" class="form-error">{{ error }}</p>
        <template #hint><template v-if="options.imageSearch">首次搜图索引会读取全部正文页并占用额外磁盘空间</template></template>
      </LibrarySettingsPanel>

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
          <LibraryCover :library="lib" class="lib-card-head" v-slot="{counts}">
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
                <RouterLink v-else :to="'/library/' + lib.id" class="lib-name" :title="lib.name">{{ lib.name }}</RouterLink>
                <button v-show="editing !== lib.id" type="button" class="icon-btn" title="重命名" aria-label="重命名书库" @click="editName(lib, $event)">
                  <Pencil :size="15" aria-hidden="true"/>
                </button>
              </div>
              <span class="lib-counts">{{ counts }}</span>
              <button v-for="item in features" :key="item.key" type="button" class="feature-switch" role="switch"
                :aria-label="lib.name + ' ' + item.label" :aria-checked="lib[item.key]" :title="item.hint"
                :aria-disabled="updating.has(lib.id)" @click.stop="toggleFeature(lib,item.key)">
                <component :is="item.icon" :size="15" aria-hidden="true"/>{{ item.label }}
              </button>
            </div>
          </LibraryCover>
          <span v-if="featureErrors[lib.id]" role="alert" class="sub-error">{{ featureErrors[lib.id] }}</span>

          <span v-if="editing === lib.id && renameError" role="alert" class="sub-error">{{ renameError }}</span>

          <!-- Offline check status -->
          <div v-if="offline?.id === lib.id" class="lib-status-bar" @click.stop>
            <LoadingIndicator v-if="offline.pending" inline :label="offline.pending"/>
            <span v-else>{{ offline.message }}</span>
            <template v-if="offline.revision">
              <span>清理会删除这些卷册的阅读进度、书单关联和手动编辑记录。</span>
              <ConfirmButton class="btn-xs btn-danger" confirm="确认清理" @confirm="clearOffline(lib.id, offline.revision)">清理离线卷册</ConfirmButton>
            </template>
          </div>

          <!-- Upload progress & results -->
          <div v-if="resultLibrary === lib.id && (importing || results.length)" class="lib-status-bar" @click.stop>
            <template v-if="importing">
              <span v-if="activeFile">{{ activeFile }}</span>
              <span v-if="uploadPercent === 100" role="status">正在检查并入库…</span>
              <template v-else>
                <span>正在上传{{ uploadPercent === undefined ? '…' : ' ' + uploadPercent + '%' }}</span>
                <button type="button" class="btn-xs" @click="cancelUpload">取消上传</button>
              </template>
            </template>
            <template v-else>
              <div v-for="(result, i) in results" :key="i" class="import-result">
                <span>{{ result.name ? result.name + ' · ' : '' }}{{ result.message }}</span>
                <RouterLink v-if="result.id" :to="'/book/' + result.id">打开卷册</RouterLink>
              </div>
              <span v-if="skippedUploads">还有 {{ skippedUploads }} 卷未上传</span>
              <button v-if="retryBatch" type="button" class="btn-xs" @click="retryUpload()">重试 ({{ retryBatch.files.length }})</button>
            </template>
          </div>
        </article>
      </div>
    </template>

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
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 304px), 1fr));
  gap: 16px;
}

.lib-card {
  position:relative;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 16px 18px 16px 16px;
  background: var(--bg-surface);
  border: 1px solid var(--border-subtle);
  border-radius: 12px;
  cursor: pointer;
  transition: border-color 0.18s var(--ease-out), background-color 0.18s var(--ease-out), box-shadow 0.18s var(--ease-out);
}
.lib-card:hover {
  border-color: var(--border-strong);
  background: var(--bg-elevated);
}
.lib-card.selected {
  border-color: var(--brand);
  background: color-mix(in srgb,var(--brand) 9%,var(--bg-surface));
  box-shadow: 0 0 0 1px var(--brand);
}

.lib-select {position:absolute; top:12px; right:10px; width:36px; height:36px; display:grid; place-items:center; cursor:pointer}
@media (hover:hover) and (pointer:fine) {
  .lib-select {opacity:0; transition:opacity .15s}
  .lib-card:is(:hover,:focus-within,.selected) .lib-select, .libs-page:has(.lib-card.selected) .lib-select {opacity:1}
}
.lib-title-text {
  flex:1;
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.lib-name {
  font-size: 18px;
  font-weight: 650;
  line-height: 28px;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.lib-name:hover {
  color: var(--accent-hover);
}

.lib-title-row {padding-right:30px; display:flex; align-items:center; gap:4px; min-width:0}
.lib-title-row button { flex:none; }
.lib-counts {
  min-height: 20px;
  margin-top: 2px;
  color: var(--text-secondary);
  font-size: 13px;
  line-height: 20px;
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
}
.lib-title-text .feature-switch {
  margin-top: 8px;
  padding: 8px 0 2px;
  border-top: 1px solid var(--border-subtle);
  border-radius: 0;
  justify-content: flex-start;
  gap: 7px;
  color: var(--text-primary);
  font-size: 14px;
  font-weight: 500;
}
.lib-title-text .feature-switch + .feature-switch {margin-top:0; border-top:0; padding:7px 0 2px}
.feature-switch[aria-disabled="true"] {cursor:wait}
.lib-title-text .feature-switch svg {color:var(--text-secondary)}
.lib-title-text .feature-switch::after {margin-left:auto}
.lib-title-text .feature-switch:hover:not(:disabled) {background:transparent; color:var(--accent-hover)}
button.feature-switch {
  justify-content: space-between;
  padding: 4px 0;
  color: var(--text-secondary);
  font-size: 13px;
  font-weight: 400;
  background: transparent;
  border: none;
}
.feature-switch::after {
  content: '';
  flex: none;
  width: 34px;
  height: 20px;
  border-radius: 10px;
  background: radial-gradient(circle at 10px 50%, #fff 6.5px, transparent 7.5px) var(--text-muted);
}
.feature-switch[aria-checked="true"]::after {
  background: radial-gradient(circle at 24px 50%, #fff 6.5px, transparent 7.5px) var(--brand);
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
.schedule-toggle {gap:8px; white-space:nowrap}
.schedule-toggle span {display:inline-flex; align-items:center; gap:6px}
.schedule-toggle .plan {color:var(--text-secondary); font-size:13px; font-variant-numeric:tabular-nums}
.schedule-toggle .failed {color:var(--danger)}
.libs-toolbar-actions button[aria-expanded=true] {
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
  overflow-wrap: anywhere;
}
.import-result {display:flex; align-items:center; gap:8px; justify-content:space-between; width:100%}
.import-result a {flex:none; color:var(--accent-hover)}

.add-fields {display:grid; grid-template-columns:minmax(130px,1fr) minmax(160px,2fr) auto auto; gap:10px 22px;
  align-items:end; margin:4px 0 10px}
.add-fields label {min-width:0; display:grid; gap:4px; font-size:13px; color:var(--text-secondary)}
.add-fields input {width:100%; min-width:0}
.add-fields .feature-switch {gap:10px; min-height:38px; color:var(--text-primary)}
#add-panel .form-error {margin-bottom:12px}
@container(max-width:720px) {
  .add-fields {grid-template-columns:repeat(2,minmax(0,1fr)); column-gap:16px}
}
@container(max-width:460px) {
  .add-fields label {grid-column:1/-1}
}
@container(max-width:310px) {
  .add-fields {grid-template-columns:minmax(0,1fr); gap:6px}
}

.modal-body {
  padding: 18px;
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

@media (max-width: 740px) {
  .libs-toolbar-actions {display:grid; width:100%; grid-template-columns:repeat(10,minmax(0,1fr)); align-items:stretch; gap:6px}
  .libs-toolbar-actions button {grid-column:span 3; font-size:13px; padding:10px 2px; gap:4px; min-height:44px}
  .libs-toolbar-actions .primary {grid-column:span 5}
  .libs-toolbar-actions .schedule-toggle {grid-column:span 4; flex-direction:column; padding:5px 2px; gap:2px; line-height:1.3}
  .schedule-toggle .plan {display:block; max-width:100%; overflow:hidden; text-overflow:ellipsis; font-size:12px}
}
@media (max-width: 600px) {
  .lib-grid {grid-template-columns:minmax(0,1fr); gap:12px}
  .lib-card {padding:12px 14px 12px 12px}
  .lib-select {top:8px; right:6px}
  .lib-title-text .feature-switch {margin-top:8px; padding-top:9px}
  .libs-toolbar {gap:4px; margin-bottom:12px}
  .libs-left {min-height:32px}
}
@media (max-width: 340px) {
  .libs-toolbar-actions :deep(svg) {display:none}
}
</style>
