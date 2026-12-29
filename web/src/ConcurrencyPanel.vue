<script setup lang="ts">
import {onUnmounted, ref, watch} from 'vue'
import {Cpu, RotateCcw} from '@lucide/vue'
import {usePanelSnapshot} from './panelSnapshot'
import LibrarySettingsPanel from './LibrarySettingsPanel.vue'
import LoadingIndicator from './LoadingIndicator.vue'
import {accountError, connectionError} from './session'

const props = defineProps<{expanded:boolean}>()
const emit = defineEmits<{dismiss: []}>()
const fields = [
  ['scan', '目录扫描'],
  ['background', '后台图片处理'],
  ['transcodes', '阅读转码'],
  ['previews', '预览图加载'],
] as const
type Limits = Record<typeof fields[number][0], number>
type Settings = {automatic:boolean; limits:Limits}
type Snapshot = Settings & {threads:number; defaults:Limits; maximum:Limits; effective:Limits; backgroundReads:number}
const url = '/api/admin/concurrency'
const draft = ref<Settings>()
const saveError = ref('')
const busy = ref(false)
const saved = ref(false)
let dirty = false
defineExpose({busy})

const {snapshot:config, loadError, retry} = usePanelSnapshot(() => props.expanded && !busy.value, async (signal):Promise<Snapshot> => {
  const response = await fetch(url, {signal})
  if (!response.ok) throw response
  return response.json()
})
watch(config, (next, previous) => {
  if (!next || dirty) return
  if (!busy.value && previous && (next.automatic !== previous.automatic || fields.some(([key]) => next.limits[key] !== previous.limits[key]))) {
    saved.value = false
  }
  draft.value = {automatic:next.automatic, limits:{...next.limits}}
}, {flush:'sync'})
function edited() {
  dirty = true
  saved.value = false
  saveError.value = ''
}
function reset() {
  if (config.value) draft.value = {automatic:true, limits:{...config.value.defaults}}
  edited()
}
const request = new AbortController()
async function save() {
  if (!draft.value || busy.value || saved.value) return
  busy.value = true
  saveError.value = ''
  try {
    const {limits, automatic} = draft.value
    const response = await fetch(url, {
      method:'PUT', signal:request.signal, headers:{'Content-Type':'application/json'}, body:JSON.stringify({...limits, automatic}),
    })
    if (!response.ok) { saveError.value = await accountError(response); return }
    config.value = await response.json()
    dirty = false
    saved.value = true
  } catch {
    if (!request.signal.aborted) saveError.value = connectionError
  } finally {
    busy.value = false
  }
}
onUnmounted(() => request.abort())
</script>

<template>
  <LibrarySettingsPanel label="并发管理" :busy="busy" :saved="saved" @dismiss="emit('dismiss')" @save="save">
    <template #summary>
      <Cpu :size="17" aria-hidden="true"/>
      <strong v-if="config">{{config.threads}} 个可用线程</strong>
      <LoadingIndicator v-else-if="!loadError" inline label="读取并发设置"/>
      <span v-if="config">全部书库共用</span>
    </template>
    <template v-if="config && draft">
      <div class="mode">
        <div class="choices" role="radiogroup" aria-label="并发模式" @input="edited">
          <label><input v-model="draft.automatic" :disabled="busy" type="radio" name="concurrency" :value="true"><span>自动调节</span></label>
          <label><input v-model="draft.automatic" :disabled="busy" type="radio" name="concurrency" :value="false"><span>固定并发</span></label>
        </div>
        <div class="live">
          <span>当前生效</span>
          <span>目录扫描 <b>{{config.effective.scan}}</b></span>
          <span>后台图片 <b>{{config.effective.background}}</b></span>
          <span v-if="config.backgroundReads < config.effective.background">阅读优先，后台读取 {{config.backgroundReads}} 路</span>
          <span v-else-if="config.effective.scan < config.limits.scan || config.effective.background < config.limits.background">读盘变慢，已降低并发</span>
        </div>
      </div>
      <div class="limits">
        <label v-for="[key, label] in fields" :key="key">
          <span>{{label}}<b>{{draft.limits[key]}} <small>/ {{config.maximum[key]}}</small></b></span>
          <input type="range" :aria-label="label" min="1" :max="config.maximum[key]" step="1"
            v-model.number="draft.limits[key]" :disabled="busy || config.maximum[key]===1" @input="edited">
        </label>
      </div>
    </template>
    <p v-if="loadError" role="alert">
      {{loadError}}<template v-if="config">，当前显示上次更新的数据</template>
      <button type="button" :disabled="busy" @click="retry++">重试</button>
    </p>
    <template v-if="config && draft" #hint>
      <span v-if="saveError" role="alert">{{saveError}}</span>
      <template v-else-if="draft.automatic">滑杆设置上限。读盘持续变慢时，目录扫描和后台图片处理会降低并发，平稳后逐步恢复。</template>
      <template v-else>按设定的并发数运行。扫描归档、计算摘要、封面和内页处理、搜图索引及作品比对共用后台读取额度。阅读优先。</template>
    </template>
    <template #secondary>
      <button class="reset" type="button" :disabled="busy" @click="reset"><RotateCcw :size="14" aria-hidden="true"/>恢复默认</button>
    </template>
  </LibrarySettingsPanel>
</template>

<style scoped>
.mode,.live {display:flex; align-items:center; flex-wrap:wrap; gap:6px 16px; font-size:13px}
.mode {margin-top:10px; justify-content:space-between}
.live {color:var(--text-secondary); gap:4px 12px; font-variant-numeric:tabular-nums}
.live b {color:var(--text-primary); font-weight:600}
.limits {display:grid; grid-template-columns:repeat(4,minmax(0,1fr)); gap:8px 32px; margin:14px 0 10px}
label {min-width:0; font-weight:500}
.limits label span {display:flex; align-items:center; gap:8px; justify-content:space-between}
.limits label b {color:var(--accent-hover); font-weight:650; font-size:16px; font-variant-numeric:tabular-nums; white-space:nowrap}
small {font-size:12px; color:var(--text-secondary); font-weight:400}
input[type=range] {display:block; width:100%; margin:1px 0 0; height:30px; padding:0; cursor:pointer;
  border:none; background:transparent; box-shadow:none; accent-color:var(--brand)}
input:disabled {cursor:default}
.reset {color:var(--text-secondary); background:transparent; border-color:transparent}
[role=alert] {color:var(--danger); margin:6px 0 0}
@container(max-width:760px) {
  .limits {grid-template-columns:repeat(2,minmax(0,1fr)); column-gap:24px}
}
@container(max-width:510px) {
  .choices {width:100%}
  .limits {column-gap:20px; margin:10px 0 6px}
  .limits label span {font-size:13px; gap:4px}
  .limits label b {font-size:15px}
  .reset {padding-left:4px}
}
@container(max-width:325px) {
  .limits {grid-template-columns:1fr}
}
</style>
