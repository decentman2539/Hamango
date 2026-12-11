<script setup lang="ts">
import {onMounted, ref} from 'vue'
import ChangePassword from './ChangePassword.vue'
import {libraries, message} from './library'
import {accountError, connectionError, user} from './session'

type Reader = {
  id: number
  email: string
  download?: boolean
  permissions?: Record<number, boolean>
}

const readers = ref<Reader[]>([])
const loading = ref(true)
const loadError = ref('')
const busyKey = ref('')
const resetTarget = ref<Reader>()

// Add reader modal
const showAddModal = ref(false)
const newEmail = ref('')
const newPassword = ref('')
const addError = ref('')
const adding = ref(false)

function hasLibraryAccess(reader: Reader, libId: number): boolean {
  return reader.permissions?.[libId] ?? (libId === 1)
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

async function togglePermission(reader: Reader, target: 'download' | number, event: Event) {
  const input = event.target as HTMLInputElement
  const allowed = input.checked
  const key = `${reader.id}:${target}`
  if (busyKey.value) {
    input.checked = !allowed
    return
  }
  busyKey.value = key
  try {
    const url = target === 'download'
      ? `/api/readers/${reader.id}/download`
      : `/api/readers/${reader.id}/libraries/${target}`
    const res = await fetch(url, {
      method: 'PUT',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify(allowed),
    })
    if (!res.ok) throw Error()
    if (target === 'download') {
      reader.download = allowed
    } else {
      reader.permissions = {...reader.permissions, [target]: allowed}
    }
  } catch {
    input.checked = !allowed
    message.value = '权限更新失败，请重试'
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
        <div class="users-count">{{ 1 + readers.length }} 位用户</div>
        <button type="button" class="primary" @click="showAddModal = true; addError = ''">
          <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"><path d="M12 5v14M5 12h14"/></svg>
          添加读者
        </button>
      </div>

      <p v-if="loadError" role="alert">{{ loadError }} <button @click="loadReaders">重试</button></p>

      <div class="users-table-wrap">
        <table class="users-table">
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
              <td class="user-email">{{ user.email }}</td>
              <td><span class="role-badge role-admin">管理员</span></td>
              <td class="muted">全部书库</td>
              <td class="muted">允许</td>
              <td class="muted">—</td>
            </tr>
            <!-- Readers -->
            <tr v-for="r in readers" :key="r.id">
              <td class="user-email">{{ r.email }}</td>
              <td><span class="role-badge role-reader">读者</span></td>
              <td>
                <div class="lib-checks">
                  <label v-for="lib in libraries" :key="lib.id" class="check-pill">
                    <input
                      type="checkbox"
                      :checked="hasLibraryAccess(r, lib.id)"
                      :disabled="busyKey === `${r.id}:${lib.id}`"
                      @change="togglePermission(r, lib.id, $event)"
                    >
                    <span>{{ lib.name }}</span>
                  </label>
                </div>
              </td>
              <td>
                <label class="check-pill">
                  <input
                    type="checkbox"
                    :checked="!!r.download"
                    :disabled="busyKey === `${r.id}:download`"
                    @change="togglePermission(r, 'download', $event)"
                  >
                  <span>{{ r.download ? '允许' : '禁止' }}</span>
                </label>
              </td>
              <td>
                <button type="button" class="btn-xs" @click="resetTarget = r">重置密码</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>

    <!-- Add Reader Modal -->
    <Teleport to="body">
      <div v-if="showAddModal" class="modal-backdrop" role="dialog" aria-modal="true" aria-label="添加读者" @click.self="showAddModal = false">
        <form class="modal-dialog" @submit.prevent="createReader">
          <div class="modal-header">
            <h2>添加读者</h2>
            <button type="button" class="modal-close" aria-label="关闭" @click="showAddModal = false">×</button>
          </div>
          <div class="modal-body form-stack">
            <label>
              <span>邮箱</span>
              <input required type="email" autocomplete="off" v-model="newEmail" placeholder="reader@example.com">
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
      </div>
    </Teleport>

    <!-- Reset Reader Password Modal -->
    <Teleport to="body">
      <div v-if="resetTarget" class="modal-backdrop" role="dialog" aria-modal="true" aria-label="重置读者密码" @click.self="resetTarget = undefined">
        <div class="modal-dialog">
          <div class="modal-header">
            <h2>重置密码 · {{ resetTarget.email }}</h2>
            <button type="button" class="modal-close" aria-label="关闭" @click="resetTarget = undefined">×</button>
          </div>
          <div class="modal-body">
            <ChangePassword :reader="resetTarget" @cancel="resetTarget = undefined" @done="resetTarget = undefined; message = '读者密码已重置'"/>
          </div>
        </div>
      </div>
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
  overflow-x: auto;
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

.user-email {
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
  background: rgba(255, 255, 255, 0.08);
  color: var(--text-secondary);
}

.lib-checks {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
}

.check-pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  color: var(--text-secondary);
  cursor: pointer;
}
.check-pill input {
  width: 15px;
  height: 15px;
  margin: 0;
  accent-color: var(--accent);
}

.btn-xs {
  padding: 4px 10px;
  font-size: 12.5px;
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
  width: min(440px, 100%);
  background: var(--bg-surface);
  border: 1px solid var(--border-strong);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-lg);
  overflow: hidden;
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

.modal-footer {
  display: flex;
  justify-content: flex-end;
  gap: 10px;
  padding: 12px 18px;
  border-top: 1px solid var(--border-subtle);
}
</style>
