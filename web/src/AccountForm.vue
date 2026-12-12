<script setup lang="ts">
import {Mail, LockKeyhole} from '@lucide/vue'
import {ref} from 'vue'
import {accountError, claim, connectionError} from './session'

const props = defineProps<{createReader?: boolean}>()
const emit = defineEmits<{done: []; cancel: []}>()
const email = ref('')
const password = ref('')
const error = ref('')
const busy = ref(false)
const remember = ref(true)

async function submit() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const action = props.createReader ? 'users' : claim.value ? 'claim' : 'login'
    const response = await fetch('/api/' + action, {
      method: 'POST',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify({email: email.value, password: password.value, remember: remember.value}),
    })
    if (!response.ok) {
      error.value = await accountError(response)
      return
    }
    password.value = ''
    emit('done')
  } catch {
    error.value = connectionError
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="auth-stage">
    <form class="auth-card" @submit.prevent="submit">
      <div class="auth-header">
        <img src="/logo.png" alt="MangaGopher" class="auth-logo">
        <h1 class="auth-title">{{ createReader ? '添加读者' : claim ? '欢迎使用 MangaGopher' : 'MangaGopher' }}</h1>
        <p class="auth-sub">{{ createReader ? '创建新的读者账号' : claim ? '创建本地管理员账号以开始使用' : '登录您的私人漫画书库' }}</p>
      </div>

      <div class="auth-fields">
        <label class="auth-field">
          <span>邮箱</span>
          <div class="input-wrap">
            <Mail class="field-icon" :size="16" aria-hidden="true"/>
            <input required type="email" autocomplete="username" v-model="email" placeholder="name@example.com">
          </div>
        </label>

        <label class="auth-field">
          <span>密码</span>
          <div class="input-wrap">
            <LockKeyhole class="field-icon" :size="16" aria-hidden="true"/>
            <input required :aria-describedby="createReader || claim ? 'password-hint' : undefined" :minlength="createReader || claim ? 8 : 1" type="password" :autocomplete="createReader || claim ? 'new-password' : 'current-password'" v-model="password" placeholder="输入密码">
          </div>
        </label>
        <small v-if="createReader || claim" id="password-hint" class="field-hint">密码至少 8 个字符</small>

        <label v-if="!createReader" class="remember-login">
          <input type="checkbox" v-model="remember">
          <span>保持登录（30 天）</span>
        </label>
      </div>

      <p role="alert" v-if="error" class="auth-error">{{ error }}</p>

      <div class="auth-actions">
        <button type="submit" class="primary auth-submit" :disabled="busy">
          {{ busy ? '请稍候…' : createReader ? '添加读者' : claim ? '创建并登录' : '登录' }}
        </button>
        <button v-if="createReader" type="button" class="auth-cancel" :disabled="busy" @click="emit('cancel')">取消</button>
      </div>
    </form>
  </div>
</template>

<style scoped>
.auth-stage {
  position: relative;
  min-height: 100dvh;
  display: grid;
  place-items: center;
  grid-template-columns: minmax(0, 1fr);
  padding: 16px;
  background: var(--bg-canvas);
}

.auth-card {
  position: relative;
  z-index: 1;
  width: min(400px, 100%);
  grid-template-columns: minmax(0, 1fr);
  padding: clamp(18px, 6%, 32px);
  border-radius: var(--radius-md);
  background: var(--bg-surface);
  border: 1px solid var(--border-subtle);
  box-shadow: var(--shadow-lg);
  display: grid;
  gap: 22px;
  animation: fadeInUp 0.28s var(--ease-out);
}

.auth-header {
  display: flex;
  flex-direction: column;
  align-items: center;
  text-align: center;
  gap: 8px;
}

.auth-logo {
  width: 58px;
  height: 58px;
  border-radius: 14px;
  box-shadow: 0 8px 24px rgba(245, 166, 35, 0.22);
  margin-bottom: 4px;
}

.auth-title {
  margin: 0;
  font-size: 22px;
  font-weight: 700;
  overflow-wrap: anywhere;
  color: #ffffff;
}

.auth-sub {
  margin: 0;
  font-size: 13.5px;
  color: var(--text-secondary);
}

.auth-fields {
  display: grid;
  gap: 15px;
}

.auth-field {
  display: grid;
  gap: 6px;
  font-size: 13px;
  font-weight: 500;
  color: var(--text-secondary);
}

.input-wrap {
  position: relative;
  display: flex;
  align-items: center;
}

.field-icon {
  position: absolute;
  left: 12px;
  color: var(--text-muted);
  pointer-events: none;
}

.input-wrap input {
  width: 100%;
  padding: 10px 12px 10px 38px;
  border-radius: 9px;
  background: rgba(15, 17, 23, 0.72);
  border: 1px solid rgba(255, 255, 255, 0.1);
  font-size: 14px;
}
.input-wrap input:focus {
  border-color: var(--accent);
  background: rgba(15, 17, 23, 0.92);
  box-shadow: 0 0 0 3px var(--accent-soft);
}

.field-hint {
  font-size: 12px;
  color: var(--text-muted);
}

.remember-login {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  color: var(--text-secondary);
  cursor: pointer;
  user-select: none;
}
.remember-login input {
  width: 15px;
  height: 15px;
  margin: 0;
  accent-color: var(--accent);
  cursor: pointer;
}

.auth-error {
  margin: 0;
  padding: 9px 12px;
  border-radius: 8px;
  background: rgba(239, 68, 68, 0.12);
  border: 1px solid rgba(239, 68, 68, 0.28);
  color: #fca5a5;
  font-size: 13px;
  text-align: center;
}

.auth-actions {
  display: grid;
  gap: 10px;
}

.auth-submit {
  width: 100%;
  padding: 11px 16px;
  border-radius: 9px;
  font-size: 14.5px;
  font-weight: 600;
}

.auth-cancel {
  width: 100%;
  padding: 10px 16px;
  border-radius: 9px;
}
</style>
