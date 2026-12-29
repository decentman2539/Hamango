<script setup lang="ts">
import {computed, onUnmounted, ref, shallowRef, watch} from 'vue'
import {Images} from '@lucide/vue'
import LibrarySettingsPanel from './LibrarySettingsPanel.vue'
import LoadingIndicator from './LoadingIndicator.vue'
import {formatBytes, imageCacheURL, previewPauseReason, readImageCache, type ImageCacheStats} from './library'
import {accountError, connectionError} from './session'

const props = defineProps<{expanded:boolean}>()
const emit = defineEmits<{dismiss: []}>()
const stats = shallowRef<ImageCacheStats>()
const paused = computed(() => stats.value && previewPauseReason(stats.value.previewStorage))
const busy = ref(false)
const saved = ref(false)
const loadError = ref('')
const saveError = ref('')
const retry = ref(0)
defineExpose({busy})

const custom = ref(false)
const unit = ref<'MiB'|'GiB'>('GiB')
const amount = ref(1)
const factor = computed(() => unit.value === 'GiB' ? 1024 : 1)
const maximum = computed(() => 1073741824 / factor.value)
const validation = computed(() => {
  if (custom.value && (!Number.isInteger(amount.value) || amount.value < 1 || amount.value > maximum.value)) {
    return '请输入 1 到 ' + maximum.value + ' 之间的整数（' + unit.value + '）'
  }
  return ''
})
let edited = false
function edit() {
  edited = true
  saved.value = false
  saveError.value = ''
}

// Refresh usage while visible, without replacing an unsaved form. Stop the
// previous read before a PUT and take a fresh snapshot after it returns.
watch([() => props.expanded, busy, retry], ([open, saving], _, cleanup) => {
  if (!open || saving) return
  const controller = new AbortController()
  const {signal} = controller
  let timer: ReturnType<typeof setTimeout> | undefined
  let fetching = false
  async function refresh() {
    clearTimeout(timer)
    if (document.hidden || fetching || signal.aborted) return
    fetching = true
    try {
      const next = await readImageCache(signal)
      if (signal.aborted) return
      const limit = next.previewStorage.limitMiB
      if (!edited && limit !== stats.value?.previewStorage.limitMiB) {
        custom.value = limit !== 0
        unit.value = limit % 1024 ? 'MiB' : 'GiB'
        amount.value = limit / factor.value || 1
        saved.value = false
      }
      stats.value = next
      loadError.value = ''
    } catch (cause) {
      if (signal.aborted) return
      const message = cause instanceof Response ? await accountError(cause) : connectionError
      if (signal.aborted) return
      loadError.value = message
      if (cause instanceof Response && (cause.status === 401 || cause.status === 403)) stats.value = undefined
    } finally {
      fetching = false
      if (!signal.aborted && !document.hidden && stats.value) timer = setTimeout(refresh, 5000)
    }
  }
  document.addEventListener('visibilitychange', refresh)
  cleanup(() => {
    controller.abort()
    clearTimeout(timer)
    document.removeEventListener('visibilitychange', refresh)
  })
  void refresh()
}, {immediate:true})

const request = new AbortController()
onUnmounted(() => request.abort())
async function save() {
  if (!stats.value || busy.value || validation.value || saved.value) return
  const limitMiB = custom.value ? amount.value * factor.value : 0
  busy.value = true
  saveError.value = ''
  try {
    const response = await fetch(imageCacheURL, {
      method:'PUT', signal:request.signal, headers:{'Content-Type':'application/json'}, body:JSON.stringify({limitMiB}),
    })
    if (!response.ok) { saveError.value = await accountError(response); return }
    stats.value.previewStorage.limitMiB = limitMiB
    saved.value = true
    edited = false
  } catch {
    if (!request.signal.aborted) saveError.value = connectionError
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <LibrarySettingsPanel label="缓存管理" :busy="busy" :saved="saved" :invalid="!!validation"
    @dismiss="emit('dismiss')" @save="save">
    <template #summary>
      <Images :size="17" aria-hidden="true"/>
      <strong>内页缩略图</strong>
      <span>全部书库共用</span>
    </template>
    <template v-if="stats">
      <div class="settings">
        <fieldset :disabled="busy" @input="edit">
          <div class="choices" role="radiogroup" aria-label="容量限制">
            <label><input v-model="custom" type="radio" name="capacity" :value="false"><span>不限</span></label>
            <label><input v-model="custom" type="radio" name="capacity" :value="true"><span>自定义</span></label>
          </div>
          <div v-if="custom" class="amount">
            <input v-model.number="amount" type="number" inputmode="numeric" aria-label="缓存上限"
              min="1" :max="maximum" :aria-invalid="!!validation">
            <select v-model="unit" aria-label="容量单位">
              <option>GiB</option>
              <option>MiB</option>
            </select>
          </div>
        </fieldset>
        <div class="usage">
          <span>已用 <b>{{ formatBytes(stats.previews.bytes) }}</b></span>
          <span>磁盘可用 <b>{{ stats.previewStorage.availableBytes === null ? '未知' : formatBytes(stats.previewStorage.availableBytes) }}</b></span>
        </div>
      </div>
      <p v-if="paused" role="status">{{ paused }}，已暂停新增内页缩略图。</p>
    </template>
    <LoadingIndicator v-else-if="!loadError" inline label="读取缓存设置"/>
    <p v-if="loadError" role="alert">
      {{ loadError }}<template v-if="stats">，当前显示上次更新的数据</template>
      <button type="button" :disabled="busy" @click="retry++">重试</button>
    </p>
    <template v-if="stats" #hint>
      <span v-if="saveError || validation" role="alert">{{ saveError || validation }}</span>
      <template v-else>达到上限后暂停新增。调低上限不会删除已有缩略图。</template>
    </template>
    <template #secondary>
      <button type="button" :disabled="busy" @click="emit('dismiss')">取消</button>
    </template>
  </LibrarySettingsPanel>
</template>

<style scoped>
.settings, fieldset, .amount, .usage {display:flex; align-items:center; flex-wrap:wrap}
.settings {gap:10px 20px; justify-content:space-between; margin:12px 0 14px}
fieldset {gap:10px; min-width:0; border:0; margin:0; padding:0; font-size:13px}
.amount {gap:6px; flex-wrap:nowrap; min-width:0}
.amount input,.amount select {height:38px; padding:6px 10px; min-width:0; font-size:14px}
.amount input {width:140px}
.usage {gap:4px 18px; color:var(--text-secondary); font-size:13px}
.usage b {white-space:nowrap; font-variant-numeric:tabular-nums; color:var(--text-primary); font-weight:600}
p {font-size:13px; margin:8px 0 12px}
[role=status] {color:var(--accent-hover)}
[role=alert] {color:var(--danger)}
@container(max-width:440px) {
  .settings {margin:10px 0}
  fieldset,.choices,.amount {width:100%}
  .amount input {flex:1}
  .usage {justify-content:space-between; width:100%; gap:6px}
}
</style>
