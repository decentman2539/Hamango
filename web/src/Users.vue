<script setup lang="ts">
import UserAvatar from './UserAvatar.vue'
import LoadingIndicator from './LoadingIndicator.vue'
import AdminDialog from './AdminDialog.vue'
import {onMounted, ref} from 'vue'
import {Plus} from '@lucide/vue'
import ChangePassword from './ChangePassword.vue'
import ReaderLibrarySelect from './ReaderLibrarySelect.vue'
import {libraries, message} from './library'
import {accountError, connectionError, user} from './session'

type Reader = {
  id: number
  email: string
  avatar?: string
  disabled?: boolean
  download?: boolean
  permissions?: Record<string, boolean>
}

const readers = ref<Reader[]>([])
const loading = ref(true)
const loadError = ref('')
const busyKey = ref('')
const resetTarget = ref<Reader>()
const resetForm = ref<InstanceType<typeof ChangePassword>>()

// Add reader modal
const showAddModal = ref(false)
const newEmail = ref('')
const newPassword = ref('')
const addError = ref('')
const adding = ref(false)

function selectedLibraries(reader: Reader): string[] {
  return libraries.value.filter(library => reader.permissions?.[library.id]).map(library => library.id)
}

async function saveLibraries(reader: Reader, selected: string[]) {
  if (busyKey.value) return
  const changes = Object.fromEntries(libraries.value
    .filter(library => !!reader.permissions?.[library.id] !== selected.includes(library.id))
    .map(library => [library.id, selected.includes(library.id)]))
  if (!Object.keys(changes).length) return
  if (message.value === '书库权限保存失败，请重试') message.value = ''
  busyKey.value = `${reader.id}:libraries`
  try {
    const res = await fetch(`/api/readers/${reader.id}/libraries`, {
      method:'PATCH',
      headers:{'Content-Type':'application/json'},
      body:JSON.stringify(changes),
    })
    if (!res.ok) throw Error()
    reader.permissions = {...reader.permissions, ...changes}
  } catch {
    message.value = '书库权限保存失败，请重试'
  } finally {
    busyKey.value = ''
  }
}

async function loadReaders() {
  loading.value = true
  loadError.value = ''
  try {
    const res = await fetch('/api/readers')
    if (!res.ok) throw Error()
    const data = await res.json()
    readers.value = Array.isArray(data) ? data : []
  } catch {
    loadError.value = '无法加载用户列表'
  } finally {
    loading.value = false
  }
}

async function createReader() {
  if (adding.value) return
  adding.value = true
  addError.value = ''
  try {
    const res = await fetch('/api/users', {
      method: 'POST',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify({email: newEmail.value, password: newPassword.value, remember: false}),
    })
    if (!res.ok) {
      addError.value = await accountError(res)
      return
    }
    newEmail.value = ''
    newPassword.value = ''
    showAddModal.value = false
    message.value = '读者已添加'
    await loadReaders()
  } catch {
    addError.value = connectionError
  } finally {
    adding.value = false
  }
}

async function toggleDownload(reader: Reader, event: Event) {
  const input = event.target as HTMLInputElement
  const allowed = input.checked
  const key = `${reader.id}:download`
  if (busyKey.value) {
    input.checked = !allowed
    return
  }
  busyKey.value = key
  try {
    const res = await fetch(`/api/readers/${reader.id}/download`, {
      method: 'PUT',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify(allowed),
    })
    if (!res.ok) throw Error()
    reader.download = allowed
  } catch {
    input.checked = !allowed
    message.value = '权限更新失败，请重试'
  } finally {
    busyKey.value = ''
  }
}

type ReaderAction = '停用'|'启用'|'删除'
const action = ref<{reader:Reader; name:ReaderAction}>()
const failure = ref('')
function ask(reader:Reader,name:ReaderAction) {
  failure.value = ''
  action.value = {reader,name}
}
async function confirmAction() {
  if (!action.value || busyKey.value) return
  const {reader,name} = action.value
  busyKey.value = String(reader.id)
  failure.value = ''
  try {
    const url = '/api/readers/'+reader.id
    const disabled = name === '停用'
    const res = name === '删除'
      ? await fetch(url,{method:'DELETE'})
      : await fetch(url+'/disabled',{method:'PUT',headers:{'Content-Type':'application/json'},body:JSON.stringify(disabled)})
    if (!res.ok) throw Error()
    if (name === '删除') readers.value = readers.value.filter(r => r.id !== reader.id)
    else reader.disabled = disabled
    action.value = undefined
    message.value = '读者已'+name
  } catch {
    failure.value = name+'失败，请重试'
  } finally {
    busyKey.value = ''
  }
}

onMounted(loadReaders)
</script>

<template>
  <div class="wrap users-page">
    <div v-if="!user?.admin" class="empty-state">需要管理员权限</div>
    <template v-else>
      <div class="users-toolbar">
        <LoadingIndicator v-if="loading && !readers.length" inline label="正在加载用户"/>
        <div v-else class="users-count">{{ 1 + readers.length }} 位用户</div>
        <button type="button" class="primary" :disabled="!!busyKey || loading" @click="showAddModal = true; addError = ''">
          <Plus :size="16" aria-hidden="true"/>
          添加读者
        </button>
      </div>

      <p v-if="loadError" role="alert">{{ loadError }} <button @click="loadReaders">重试</button></p>

      <div class="users-table-wrap">
        <table class="users-table" aria-label="用户管理">
          <thead>
            <tr>
              <th>账号</th>
              <th>角色</th>
              <th>可访问书库</th>
              <th>下载权限</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <!-- Current Admin -->
            <tr>
              <td class="user-email"><div><UserAvatar :account="user"/><span>{{ user.email }}</span></div></td>
              <td><span class="role-badge role-admin">管理员</span></td>
              <td class="access">
                <ReaderLibrarySelect :model-value="libraries.map(library => library.id)" :label="user.email" disabled/>
              </td>
              <td class="download">
                <label class="check-pill"><input type="checkbox" :aria-label="user.email + ' 下载权限'" checked disabled>允许</label>
              </td>
              <td class="muted placeholder">—</td>
            </tr>
            <!-- Readers -->
            <tr v-for="r in readers" :key="r.id">
              <td class="user-email"><div><UserAvatar :account="r"/><span>{{ r.email }}</span></div></td>
              <td><span class="role-badge role-reader" :class="{inactive:r.disabled}">{{ r.disabled ? '已停用' : '读者' }}</span></td>
              <td class="access">
                <ReaderLibrarySelect :model-value="selectedLibraries(r)" :label="r.email"
                  :busy="busyKey === `${r.id}:libraries`" :disabled="!!busyKey && busyKey !== `${r.id}:libraries`"
                  @update:model-value="saveLibraries(r, $event)"/>
              </td>
              <td class="download">
                <label class="check-pill">
                  <input
                    type="checkbox"
                    :aria-label="r.email + ' 下载权限'"
                    :checked="!!r.download"
                    :disabled="!!busyKey"
                    @change="toggleDownload(r, $event)"
                  >
                  <span>{{ r.download ? '允许' : '禁止' }}</span>
                </label>
              </td>
              <td class="manage">
                <div>
                  <button class="btn-xs" :disabled="!!busyKey" @click="resetTarget = r">重置密码</button>
                  <button class="btn-xs" :disabled="!!busyKey" @click="ask(r,r.disabled?'启用':'停用')">{{ r.disabled?'启用':'停用' }}</button>
                  <button class="btn-xs danger" :disabled="!!busyKey" @click="ask(r,'删除')">删除</button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>

    <!-- Add Reader Modal -->
    <Teleport to="body">
      <AdminDialog v-if="showAddModal" title="添加读者" :busy="adding" @dismiss="showAddModal = false">
        <form @submit.prevent="createReader">
          <div class="modal-body form-stack">
            <label>
              <span>邮箱</span>
              <input autofocus required type="email" autocomplete="off" v-model="newEmail" placeholder="reader@example.com">
            </label>
            <label>
              <span>初始密码（至少 8 位）</span>
              <input required minlength="8" type="password" autocomplete="new-password" v-model="newPassword" placeholder="••••••••">
            </label>
            <p v-if="addError" role="alert" class="form-error">{{ addError }}</p>
          </div>
          <div class="modal-footer">
            <button type="button" :disabled="adding" @click="showAddModal = false">取消</button>
            <button type="submit" class="primary" :disabled="adding">创建读者</button>
          </div>
        </form>
      </AdminDialog>
    </Teleport>

    <AdminDialog v-if="action" :title="action.name+'读者'" :busy="!!busyKey" @dismiss="action=undefined">
      <div class="modal-body">
        <strong>{{action.reader.email}}</strong>
        <p v-if="action.name==='删除'">永久删除此账号及其密钥、书库授权、阅读进度、偏好、收藏、稍后阅读和创建的所有书单（含公开书单）。此操作无法撤销。</p>
        <p v-else-if="action.name==='停用'">立即退出所有设备并暂停密钥访问。书库授权和个人记录会保留。</p>
        <p v-else>恢复登录和原有密钥的访问权限。读者需要重新登录。</p>
        <p v-if="failure" role="alert">{{failure}}</p>
      </div>
      <div class="modal-footer">
        <button autofocus :disabled="!!busyKey" @click="action=undefined">取消</button>
        <button :class="action.name==='删除'?'danger':'primary'" :disabled="!!busyKey" @click="confirmAction">确认{{action.name}}</button>
      </div>
    </AdminDialog>

    <!-- Reset Reader Password Modal -->
    <Teleport to="body">
      <AdminDialog v-if="resetTarget" :title="'重置密码 · ' + resetTarget.email" :busy="resetForm?.busy" @dismiss="resetTarget = undefined">
        <div>
          <div class="modal-body">
            <ChangePassword ref="resetForm" :reader="resetTarget" @cancel="resetTarget = undefined" @done="resetTarget = undefined; message = '读者密码已重置'"/>
          </div>
        </div>
      </AdminDialog>
    </Teleport>
  </div>
</template>

<style scoped>
.users-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 14px;
}

.users-count {
  font-size: 13.5px;
  color: var(--text-secondary);
}

.users-table-wrap {
  background: var(--bg-surface);
  border: 1px solid var(--border-subtle);
  border-radius: var(--radius-md);
  container-type: inline-size;
  overflow-wrap: anywhere;
}

.users-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 13.5px;
}

.users-table th,
.users-table td {
  padding: 11px 16px;
  text-align: left;
  border-bottom: 1px solid var(--border-subtle);
  vertical-align: middle;
}

.users-table th {
  white-space: nowrap;
  font-size: 12px;
  font-weight: 600;
  color: var(--text-muted);
  text-transform: uppercase;
  letter-spacing: 0.04em;
  background: rgba(255, 255, 255, 0.02);
}

.users-table tbody tr:last-child td {
  border-bottom: 0;
}

.users-table tbody tr:hover {
  background: rgba(255, 255, 255, 0.025);
}

.user-email > div { display:flex; gap:10px; align-items:center; }
.user-email {
  width: 26%;
  font-weight: 500;
  color: var(--text-primary);
}

.muted {
  color: var(--text-secondary);
  font-size: 13px;
}

.role-badge {
  display: inline-flex;
  padding: 2px 9px;
  border-radius: 999px;
  font-size: 12px;
  font-weight: 600;
}
.role-admin {
  background: var(--accent-soft);
  color: var(--accent-hover);
}
.role-reader {
  background: var(--bg-hover);
  color: var(--text-secondary);
}

.check-pill {
  min-width: 0;
  min-height: 32px;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  color: var(--text-secondary);
  cursor: pointer;
}
.check-pill input {
  flex: none;
  width: 15px;
  height: 15px;
  margin: 0;
  accent-color: var(--accent);
}

.btn-xs {
  white-space: nowrap;
  padding: 4px 10px;
  font-size: 12.5px;
}

.manage div {display:flex; flex-wrap:wrap; gap:6px}
.danger,.inactive {color:var(--danger)}
.inactive {white-space:nowrap;background:color-mix(in srgb,var(--danger) 10%,transparent)}
.check-pill:has(:disabled) {cursor:default}
@container (max-width: 800px) {
  .users-table, .users-table tbody { display: block; }
  .users-table thead {
    position: absolute;
    clip-path: inset(50%);
    width: 1px;
    height: 1px;
    overflow: hidden;
  }
  .users-table tbody tr {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto;
    align-items: center;
    gap: 10px;
    padding: 16px;
  }
  .users-table tbody tr + tr { border-top: 1px solid var(--border-subtle); }
  .users-table td { padding: 0; border: 0; min-width: 0; }
  .user-email { width: auto; font-size: 15px; }
  .access { grid-column: 1 / -1; }
  .access::before, .download::before {
    display: block;
    color: var(--text-muted);
    font-size: 12px;
    margin-bottom: 4px;
  }
  .access::before { content: '可访问书库'; }
  .download::before { content: '下载权限'; }
  .placeholder { display: none; }
  .manage {grid-column:1 / -1}
  .btn-xs { min-height: 40px; }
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

.modal-footer {
  display: flex;
  justify-content: flex-end;
  gap: 10px;
  padding: 12px 18px;
  border-top: 1px solid var(--border-subtle);
}
</style>
