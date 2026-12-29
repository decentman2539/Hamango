<script setup lang="ts">
import {computed, onUnmounted, ref, watch} from 'vue'
import {Images} from '@lucide/vue'
import {usePanelSnapshot} from './panelSnapshot'
import LibrarySettingsPanel from './LibrarySettingsPanel.vue'
import LoadingIndicator from './LoadingIndicator.vue'
import {formatBytes, imageCacheURL, previewPauseReason, readImageCache} from './library'
import {accountError, connectionError} from './session'

const props = defineProps<{expanded:boolean}>()
const emit = defineEmits<{dismiss: []}>()
const busy = ref(false)
const saved = ref(false)
const saveError = ref('')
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

const {snapshot:stats, loadError, retry} = usePanelSnapshot(() => props.expanded && !busy.value, readImageCache)
const paused = computed(() => stats.value && previewPauseReason(stats.value.previewStorage))
watch(stats, (next, previous) => {
  if (!next) return
  const limit = next.previewStorage.limitMiB
  if (!edited && limit !== previous?.previewStorage.limitMiB) {
    custom.value = limit !== 0
    unit.value = limit % 1024 ? 'MiB' : 'GiB'
    amount.value = limit / factor.value || 1
    saved.value = false
  }
})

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
      <template v-else-if="custom && !paused">满额暂停新增，保留已有缩略图</template>
    </template>
    <template #secondary>
      <button type="button" :disabled="busy" @click="emit('dismiss')">取消</button>
    </template>
  </LibrarySettingsPanel>
</template>

<style scoped>
.settings, fieldset, .amount, .usage {display:flex; align-items:center; flex-wrap:wrap}
.settings {gap:10px 20px; justify-content:space-between; margin:4px 0 10px}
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
  .settings {margin:6px 0 10px}
  fieldset,.choices,.amount {width:100%}
  .amount input {flex:1}
  .usage {justify-content:space-between; width:100%; gap:6px}
}
</style>
