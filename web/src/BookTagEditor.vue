<script setup lang="ts">
import {computed, ref, watch} from 'vue'
import {message, type Book} from './library'
import {updateBookTags} from './bookEdits'
import MetadataValues from './MetadataValues.vue'

const props = defineProps<{book: Book}>()
const emit = defineEmits<{saved: []}>()
const original = ref(new Set(props.book.tags))
const tags = ref<string[] | null>([...original.value])
const editor = ref<InstanceType<typeof MetadataValues>>()
const pending = ref('')
const saving = ref(false)
const changes = computed(() => {
  const draft = new Set(tags.value)
  return {
    add: [...draft].filter(tag => !original.value.has(tag)),
    remove: [...original.value].filter(tag => !draft.has(tag)),
  }
})
const dirty = computed(() => !!(pending.value.trim() || changes.value.add.length || changes.value.remove.length))
defineExpose({dirty})

watch(() => props.book.tags, current => {
  if (dirty.value || saving.value) return
  original.value = new Set(current)
  tags.value = [...original.value]
})

async function save() {
  if (saving.value) return
  editor.value?.append()
  saving.value = true
  try {
    await updateBookTags(props.book.id, changes.value.add, changes.value.remove)
    original.value = new Set(tags.value)
    emit('saved')
  } catch (err) {
    message.value = err instanceof Error ? err.message : '标签保存失败'
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <form class="tag-editor" @submit.prevent="save">
    <fieldset :disabled="saving">
      <MetadataValues ref="editor" v-model="tags" v-model:pending="pending" label="标签" tags/>
      <div v-if="dirty" class="actions">
        <button type="submit" class="primary">保存标签</button>
        <button type="button" @click="pending=''; tags=[...original]">撤销</button>
      </div>
    </fieldset>
  </form>
</template>

<style scoped>
.tag-editor fieldset {border:0;padding:0;margin:16px 0 0;min-width:0;display:grid;gap:8px}
</style>
