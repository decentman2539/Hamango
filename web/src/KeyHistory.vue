<script setup lang="ts">
import {computed, ref, watch} from 'vue'
import AdminDialog from './AdminDialog.vue'
import {dayQuery, historyBounds} from './activityTime'

const props = defineProps<{keys:{id:number;label:string}[]; selected:number; outcomes:Record<string,string>}>()
defineEmits<{dismiss:[]}>()
interface Call {keyId:number;at:number;route:string;status:number;result:string}
const filter = ref(props.selected ? String(props.selected) : '')
const day = ref('')
const cursors = ref<number[]>([])
const before = computed(() => cursors.value.at(-1))
const next = ref<number>()
const records = ref<Call[]>([])
const list = ref<HTMLElement>()
const attempt = ref(0)
const failed = ref(false)
const loading = ref(false)
const names = computed(() => new Map(props.keys.map(k=>[k.id,k.label])))

watch([filter,day],()=>{cursors.value=[]},{flush:'sync'})
watch([filter,day,before,attempt], async (_,__,cleanup)=>{
  const controller = new AbortController()
  cleanup(()=>controller.abort())
  const params = dayQuery(day.value)
  if (filter.value) params.set('keyId',filter.value)
  if (before.value) params.set('before',String(before.value))
  failed.value = false
  loading.value = true
  records.value = []
  next.value = undefined
  if (list.value) list.value.scrollTop = 0
  try {
    const response = await fetch('/api/me/api-keys/calls?'+params,{signal:controller.signal})
    if (!response.ok) throw Error()
    const page = await response.json()
    if (controller.signal.aborted) return
    records.value = page.items
    next.value = page.next
  } catch {
    if (!controller.signal.aborted) failed.value = true
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
},{immediate:true})
</script>

<template>
  <AdminDialog class="history" title="密钥调用记录" @dismiss="$emit('dismiss')">
    <div class="filters">
      <select v-model="filter" aria-label="筛选密钥">
        <option value="">全部密钥（含已撤销）</option>
        <option v-for="key in keys" :key="key.id" :value="String(key.id)">#{{ key.id }} {{ key.label }}</option>
        <option v-if="filter && !names.has(Number(filter))" :value="filter">#{{ filter }} 已撤销</option>
      </select>
      <input type="date" v-model="day" v-bind="historyBounds()" aria-label="调用日期">
      <button v-if="day" @click="day=''">清除日期</button>
    </div>
    <div class="records" ref="list" :aria-busy="loading">
      <p v-if="failed" role="alert">无法加载调用记录 <button @click="attempt++">重试</button></p>
      <p v-else-if="loading">正在加载…</p>
      <p v-else-if="!records.length">所选时段暂无调用</p>
      <div v-for="(call,i) in records" :key="i" class="entry">
        <time>{{ new Date(call.at).toLocaleString('zh-CN') }}</time>
        <button class="key" :title="'仅查看此密钥'" @click="filter=String(call.keyId)">#{{ call.keyId }} {{ names.get(call.keyId) ?? '已撤销' }}</button>
        <code>{{ call.route }}</code>
        <strong :class="{bad:call.status >= 400}">{{ call.status || '' }} {{ outcomes[call.result] }}</strong>
      </div>
    </div>
    <footer>
      <span>保留 90 天 · 第 {{ cursors.length+1 }} 页</span>
      <button :disabled="loading || !before" @click="cursors.pop()">上一页</button>
      <button :disabled="loading || !next" @click="next && cursors.push(next)">下一页</button>
    </footer>
  </AdminDialog>
</template>

<style scoped>
dialog.history {width:min(820px,calc(100% - 24px));font-size:13px}
.filters,footer {display:flex;align-items:center;flex-wrap:wrap;gap:8px;padding:12px 16px}
input,select,button {min-width:0;max-width:100%;padding:6px 10px;font-size:13px}
input,select {width:auto;color-scheme:inherit}
.records {overflow:auto;max-height:55dvh;padding-inline:16px;min-height:96px}
.records p {text-align:center;padding:20px 0}
.entry {display:grid;grid-template-columns:auto minmax(76px,1fr) minmax(150px,2fr) auto;align-items:center;gap:4px 12px;padding:10px 0;border-bottom:1px solid var(--border-subtle)}
time,footer {color:var(--text-secondary);font-variant-numeric:tabular-nums}
footer span {margin-right:auto}
.key {display:block;border:0;background:none;padding:0;text-align:left;color:var(--accent);text-overflow:ellipsis;white-space:nowrap;overflow:hidden}
code {overflow-wrap:anywhere;white-space:normal}
.bad {color:var(--error)}
@media (max-width:640px) {
  .entry {grid-template-columns:minmax(0,1fr) auto}
  .entry time {grid-column:1/-1}
  .entry .key {grid-row:2}
  code {grid-column:1/-1}
  strong {grid-column:2;grid-row:2}
  footer span {flex:1 0 100%}
}
</style>
