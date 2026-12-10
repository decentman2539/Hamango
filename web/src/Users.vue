<script setup lang="ts">
import {onMounted, ref} from 'vue'
import {libraries, message} from './library'
import {accountError, connectionError, user} from './session'

type Reader = {
  id: number
  email: string
  download?: boolean
  libraries: number[]
}

const readers = ref<Reader[]>([])
const loading = ref(true)
const loadError = ref('')
const busyKey = ref('')

// Add reader modal
const showAddModal = ref(false)
const newEmail = ref('')
const newPassword = ref('')
const addError = ref('')
const adding = ref(false)

async function loadReaders() {
  loading.value = true
  loadError.value = ''
  try {
    const res = await fetch('/api/readers')
    if (!res.ok) throw Error()
    readers.value = await res.json()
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

async function togglePermission(reader: Reader, target: 'download' | number, allowed: boolean) {
  const key = `${reader.id}:${target}`
  if (busyKey.value) return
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
      reader.libraries = allowed
        ? [...new Set([...reader.libraries, target])]
        : reader.libraries.filter(id => id !== target)
    }
  } catch {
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
            </tr>
          </thead>
          <tbody>
            <!-- Current Admin -->
            <tr>
              <td class="user-email">{{ user.email }}</td>
              <td><span class="role-badge role-admin">管理员</span></td>
              <td class="muted">全部书库</td>
              <td class="muted">允许</td>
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
                      :checked="r.libraries.includes(lib.id)"
                      :disabled="busyKey === `${r.id}:${lib.id}`"
                      @change="togglePermission(r, lib.id, ($event.target as HTMLInputElement).checked)"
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
                    @change="togglePermission(r, 'download', ($event.target as HTMLInputElement).checked)"
                  >
                  <span>{{ r.download ? '允许' : '禁止' }}</span>
                </label>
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
  </div>
</template>

<style scoped>
.users-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 16px;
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
  font-size: 14px;
}

.users-table th,
.users-table td {
  padding: 12px 16px;
  text-align: left;
  border-bottom: 1px solid var(--border-subtle);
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
  background: rgba(255, 255, 255, 0.02);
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
  gap: 8px;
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
  width: min(420px, 100%);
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
  font-size: 16px;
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
