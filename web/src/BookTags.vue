<script setup lang="ts">
import {nextTick, onUnmounted, ref} from 'vue'
import {message, type Book} from './library'
import {user} from './session'
import {updateBookTags} from './bookEdits'

const props = defineProps<{book: Book; aliases?: Record<string, string>}>()
const expanded = ref(false)
const visibleLimit = 16
const emit = defineEmits<{saved: []}>()
const editing = ref(false)
const saving = ref(false)
const draft = ref('')
const editor = ref<HTMLInputElement>()
const addButton = ref<HTMLButtonElement>()
const error = ref('')
let active = true
onUnmounted(() => { active = false })

async function openInput() {
  error.value = ''
  draft.value = ''
  editing.value = true
  await nextTick()
  editor.value?.focus()
}

async function closeEditor() {
  editing.value = false
  draft.value = ''
  error.value = ''
  await nextTick()
  if (document.activeElement === document.body) addButton.value?.focus()
}

async function addTags() {
  const current = props.book
  if (saving.value) return
  const parts = draft.value
    .split(/[,，\n]/)
    .map(t => t.trim())
    .filter(Boolean)
  if (!parts.length) {
    void closeEditor()
    return
  }
  const existing = new Set(current.tags)
  const add = [...new Set(parts)].filter(t => !existing.has(t))
  if (!add.length) {
    void closeEditor()
    return
  }
  error.value = ''
  saving.value = true
  try {
    await updateBookTags(current.id, add, [])
    if (active) {
      void closeEditor()
      emit('saved')
    }
  } catch {
    if (active) error.value = '添加失败，请重试'
    else message.value = `《${current.title}》的标签保存失败`
  } finally {
    saving.value = false
  }
}

async function removeTag(tag: string) {
  const current = props.book
  if (saving.value) return
  error.value = ''
  saving.value = true
  try {
    await updateBookTags(current.id, [], [tag])
    if (active) emit('saved')
  } catch {
    if (active) error.value = '移除失败，请重试'
    else message.value = `《${current.title}》的标签移除失败`
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div v-if="book.tags.length || user?.admin" class="inline-tags" aria-label="标签">
    <span class="tags-label">标签</span>
    <span v-for="tag in expanded ? book.tags : book.tags.slice(0, visibleLimit)" :key="tag" class="tag-pill">
      <RouterLink :title="aliases?.[tag]" :to="{path: '/library/' + book.libraryId, query: {tag}}">{{tag}}</RouterLink>
      <button v-if="user?.admin" type="button" class="tag-remove" :disabled="saving" :aria-label="'移除标签 ' + tag" @click="removeTag(tag)">×</button>
    </span>
    <button v-if="book.tags.length > visibleLimit" type="button" class="tag-more" :aria-expanded="expanded" @click="expanded=!expanded">
      {{expanded ? '收起' : '+' + (book.tags.length - visibleLimit)}}
    </button>
    <form v-if="editing" class="tag-inline-form" @submit.prevent="addTags">
      <input
        ref="editor"
        v-model="draft"
        type="text"
        class="tag-inline-input"
        aria-label="标签名称" placeholder="逗号分隔"
        :disabled="saving"
        @keydown.esc.prevent="closeEditor"
      >
      <button type="submit" class="tag-inline-save" :disabled="saving">添加</button>
      <button type="button" class="tag-inline-cancel" :disabled="saving" @click="closeEditor">取消</button>
    </form>
    <button
      v-else-if="user?.admin"
      ref="addButton"
      type="button"
      class="tag-add-btn"
      title="添加标签"
      aria-label="添加标签"
      @click="openInput"
    >
      <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round"><path d="M12 5v14M5 12h14"/></svg>
    </button>
    <span v-if="error" role="alert" class="tag-error">{{error}}</span>
  </div>
</template>

<style scoped>
.inline-tags {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}

.tags-label {
  font-size: 12px;
  color: var(--text-muted);
  margin-right: 2px;
}

.tag-pill {
  display: inline-flex;
  max-width: 100%;
  overflow-wrap: anywhere;
  align-items: center;
  gap: 4px;
  padding: 2px 9px;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.08);
  border: 1px solid rgba(255, 255, 255, 0.12);
  font-size: 12px;
  color: var(--text-primary);
  line-height: 1.5;
}
.tag-more { font-size: 12px; padding: 3px 9px; border-radius: 999px; color:var(--accent) }
.tag-remove { flex-shrink: 0; }
.tag-pill a:hover {
  color: var(--accent-hover);
}

.tag-remove {
  display: inline-grid;
  place-items: center;
  width: 15px;
  height: 15px;
  padding: 0;
  border: 0;
  border-radius: 999px;
  background: transparent;
  color: var(--text-muted);
  font-size: 13px;
  line-height: 1;
}
.tag-remove:hover:not(:disabled) {
  background: rgba(255, 255, 255, 0.14);
  color: var(--text-primary);
}

.tag-add-btn {
  display: inline-grid;
  place-items: center;
  width: 24px;
  height: 24px;
  padding: 0;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.07);
  border: 1px dashed rgba(255, 255, 255, 0.22);
  color: var(--text-secondary);
  transition: background-color 0.16s var(--ease-out), border-color 0.16s var(--ease-out), color 0.16s var(--ease-out);
}
.tag-add-btn:hover {
  background: var(--accent-soft);
  border-color: var(--accent);
  color: var(--accent-hover);
}

.tag-inline-form {
  display: inline-flex;
  max-width:100%;
  flex-wrap:wrap;
  align-items: center;
  gap: 6px;
}

.tag-inline-input {
  width: min(100%,210px);
  padding: 3px 10px;
  font-size: 12.5px;
  border-radius: 999px;
  background: rgba(15, 17, 23, 0.8);
  border: 1px solid rgba(255, 255, 255, 0.2);
}

.tag-inline-save,
.tag-inline-cancel {
  padding: 3px 10px;
  font-size: 12px;
  border-radius: 999px;
}

.tag-error {
  font-size: 12px;
  color: var(--danger);
}
</style>
