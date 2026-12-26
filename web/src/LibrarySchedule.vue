<script setup lang="ts">
import {computed, onMounted, onUnmounted, ref} from 'vue'
import {CalendarClock} from '@lucide/vue'
import LibrarySettingsPanel from './LibrarySettingsPanel.vue'
import type {ScanSchedule} from './library'
import {accountError, connectionError, user} from './session'

defineProps<{expanded:boolean}>()
const emit = defineEmits<{dismiss: []}>()
const url = '/api/admin/scan-schedule'
const saved = ref<ScanSchedule>()
const loadError = ref('')
const ready = computed(() => !!saved.value || !!loadError.value)
const request = new AbortController()
async function load() {
  loadError.value = ''
  try {
    const response = await fetch(url, {signal:request.signal})
    if (!response.ok) { loadError.value = await accountError(response); return }
    saved.value = await response.json()
    reset()
  } catch {
    if (!request.signal.aborted) loadError.value = connectionError
  }
}
onMounted(load)
onUnmounted(() => request.abort())

const days = ['一','二','三','四','五','六','日']
const modes = {off:'关闭', interval:'固定间隔', daily:'每天', weekly:'每周', monthly:'每月'}
const twoDigits = (n:number) => String(n).padStart(2,'0')
const ordinal = (n:number) => n === -1 ? '最后一个' : '第 ' + n + ' 个'
const summary = computed(() => {
  const plan = saved.value
  if (!plan) return loadError.value ? '读取失败，重试' : '读取中…'
  switch (plan.mode) {
    case 'off': return '关闭'
    case 'interval': return plan.minutes % 60 ? '每 ' + plan.minutes + ' 分钟' : '每 ' + plan.minutes / 60 + ' 小时'
    case 'daily': return '每天 ' + plan.time
    case 'weekly': return '每周' + plan.weekdays.map(day => days[day-1]).join('、') + ' ' + plan.time
    case 'monthly': return 'day' in plan ? '每月 ' + plan.day + ' 日 ' + plan.time
      : '每月' + ordinal(plan.week) + '周' + days[plan.weekday-1] + ' ' + plan.time
  }
})
const compact = computed(() => {
  const plan = saved.value
  if (plan?.mode === 'weekly' && plan.weekdays.length > 2) return '每周 ' + plan.weekdays.length + ' 天 ' + plan.time
  if (plan?.mode === 'monthly' && 'week' in plan) return summary.value.replace(/ (\d) /, '$1')
  return summary.value
})

type Draft = {
  mode: ScanSchedule['mode']
  interval: number
  unit: 'minutes' | 'hours'
  hour: string
  minute: string
  weekdays: number[]
  monthly: 'date' | 'weekday'
  day: number
  week: number
  weekday: number
}
const draft = ref<Draft>()
const busy = ref(false)
const confirmed = ref(false)
const error = ref('')
function edited() {
  confirmed.value = false
  error.value = ''
}
function reset() {
  const plan = saved.value
  if (!plan) return
  const minutes = plan.mode === 'interval' ? plan.minutes : 60
  const [hour, minute] = ('time' in plan ? plan.time : '03:00').split(':')
  draft.value = {
    mode: plan.mode,
    interval: minutes % 60 ? minutes : minutes / 60,
    unit: minutes % 60 ? 'minutes' : 'hours',
    hour, minute,
    weekdays: plan.mode === 'weekly' ? [...plan.weekdays] : [7],
    monthly: 'week' in plan ? 'weekday' : 'date',
    day: 'day' in plan ? plan.day : 1,
    week: 'week' in plan ? plan.week : 1,
    weekday: 'weekday' in plan ? plan.weekday : 7,
  }
  edited()
}
defineExpose({busy, ready, loadError, summary, compact, reset, load})

const maxInterval = computed(() => draft.value?.unit === 'hours' ? 8760 : 525600)
const validation = computed(() => {
  const d = draft.value
  if (d?.mode === 'interval' && (!Number.isInteger(d.interval) || d.interval < 1 || d.interval > maxInterval.value)) {
    return '间隔应为 1 到 ' + maxInterval.value + ' 之间的整数'
  }
  if (d?.mode === 'weekly' && !d.weekdays.length) return '请至少选择一天'
  return ''
})

function schedule(d:Draft): ScanSchedule {
  const {mode, interval, unit, weekdays, day, week, weekday} = d
  const time = d.hour + ':' + d.minute
  switch (mode) {
    case 'off': return {mode}
    case 'interval': return {mode, minutes:interval * (unit === 'hours' ? 60 : 1)}
    case 'daily': return {mode, time}
    case 'weekly': return {mode, time, weekdays:[...weekdays].sort((a,b) => a-b)}
    case 'monthly': return d.monthly === 'date' ? {mode, time, day} : {mode, time, week, weekday}
  }
}

async function save() {
  if (!draft.value || validation.value || busy.value || confirmed.value) return
  const plan = schedule(draft.value)
  const editor = user.value
  busy.value = true
  error.value = ''
  try {
    const response = await fetch(url, {
      method:'PUT',
      headers:{'Content-Type':'application/json'},
      body:JSON.stringify(plan),
    })
    if (user.value !== editor) return
    if (!response.ok) { error.value = await accountError(response); return }
    saved.value = plan
    confirmed.value = true
  } catch {
    error.value = connectionError
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <LibrarySettingsPanel v-if="expanded && draft" label="定时扫描" :busy="busy" :saved="confirmed"
    :invalid="!!validation" @dismiss="emit('dismiss')" @save="save" @input="edited">
    <template #summary>
      <CalendarClock :size="17" aria-hidden="true"/>
      <strong>增量扫描</strong>
      <span>全部书库</span>
    </template>
    <fieldset :disabled="busy">
      <label class="field frequency">扫描频率
        <select v-model="draft.mode">
          <option v-for="(name, mode) in modes" :key="mode" :value="mode">{{ name }}</option>
        </select>
      </label>
      <div v-if="draft.mode === 'interval'" class="field">
        <label for="schedule-interval">间隔</label>
        <div class="pair">
          <input id="schedule-interval" v-model.number="draft.interval" type="number" inputmode="numeric" min="1" :max="maxInterval" required>
          <select v-model="draft.unit" aria-label="间隔单位">
            <option value="minutes">分钟</option>
            <option value="hours">小时</option>
          </select>
        </div>
      </div>
      <div v-if="draft.mode === 'weekly'" class="field">
        <span>执行星期</span>
        <div class="choices week" role="group" aria-label="执行星期">
          <label v-for="(name, i) in days" :key="name">
            <input v-model="draft.weekdays" type="checkbox" :value="i+1" :aria-label="'周'+name">
            <span>{{name}}</span>
          </label>
        </div>
      </div>
      <template v-if="draft.mode === 'monthly'">
        <div class="field">
          <span>重复方式</span>
          <div class="choices" role="radiogroup" aria-label="重复方式">
            <label><input type="radio" v-model="draft.monthly" name="monthly" value="date"><span>按日期</span></label>
            <label><input type="radio" v-model="draft.monthly" name="monthly" value="weekday"><span>按星期</span></label>
          </div>
        </div>
        <label v-if="draft.monthly === 'date'" class="field">每月日期
          <select v-model="draft.day">
            <option v-for="n in 31" :key="n" :value="n">{{ n }} 日</option>
          </select>
        </label>
        <div v-else class="field">
          <span>执行日期</span>
          <div class="pair">
            <select v-model="draft.week" aria-label="每月次序">
              <option v-for="n in [1,2,3,4,5,-1]" :value="n" :key="n">{{ordinal(n)}}</option>
            </select>
            <select v-model="draft.weekday" aria-label="每月星期">
              <option v-for="(day,i) in days" :key="day" :value="i+1">周{{day}}</option>
            </select>
          </div>
        </div>
      </template>
      <div v-if="draft.mode !== 'off' && draft.mode !== 'interval'" class="field">
        <span>执行时间</span>
        <div class="pair time">
          <select v-model="draft.hour" aria-label="小时">
            <option v-for="n in 24" :key="n" :value="twoDigits(n-1)">{{twoDigits(n-1)}} 时</option>
          </select>
          <select v-model="draft.minute" aria-label="分钟">
            <option v-for="n in 60" :key="n" :value="twoDigits(n-1)">{{twoDigits(n-1)}} 分</option>
          </select>
        </div>
      </div>
    </fieldset>
    <template #hint>
      <span v-if="error || validation" role="alert">{{error || validation}}</span>
      <template v-else-if="draft.mode === 'off'">关闭后仍可手动扫描。</template>
      <template v-else-if="draft.mode === 'interval'">从启用计划或服务启动时开始计时。</template>
      <template v-else>
        按服务器本地时间执行。
        <template v-if="draft.mode === 'monthly' && draft.monthly === 'date' && draft.day > 28">当月没有这一天时，在最后一天执行。</template>
        <template v-if="draft.mode === 'monthly' && draft.monthly === 'weekday' && draft.week === 5">当月没有第 5 个周{{days[draft.weekday-1]}}时，跳过该月。</template>
      </template>
    </template>
    <template #secondary>
      <button type="button" :disabled="busy" @click="emit('dismiss')">取消</button>
    </template>
  </LibrarySettingsPanel>
</template>

<style scoped>
fieldset label {margin:0}
.pair {display:flex; align-items:center}
fieldset {border:0; min-width:0; margin:12px 0 16px; padding:0; display:flex; flex-wrap:wrap; gap:12px 20px}
.field {display:grid; gap:7px; font-size:13px; font-weight:500; min-width:0}
input,select {font-weight:400; font-size:14px; height:38px; padding:6px 10px; min-width:0; max-width:100%; width:100%}
.frequency {width:140px}
.pair {gap:6px}
.pair select {width:auto; flex:1 0 auto}
.pair input {width:108px}
.time {font-variant-numeric:tabular-nums}
.choices {display:flex; gap:4px}
.choices label {display:block; position:relative; flex:1}
.choices input {position:absolute; inset:0; margin:0; opacity:0; cursor:pointer}
.choices span {display:grid; place-items:center; white-space:nowrap; height:38px; padding:0 12px; border-radius:var(--radius-sm);
  background:var(--bg-input); border:1px solid var(--border-subtle)}
.week span {min-width:38px; padding:0}
.choices input:checked + span {color:var(--accent-hover); font-weight:600; background:var(--accent-soft); border-color:var(--brand)}
.choices input:focus-visible + span {outline:2px solid var(--accent); outline-offset:1px}
[role=alert] {color:var(--danger)}
@container(max-width:810px) {
  fieldset {display:grid; grid-template-columns:repeat(2,minmax(0,1fr)); column-gap:16px}
  .field,.pair input {width:auto}
  .pair > * {flex:1; width:0}
  .week span {min-width:0}
}
@container(max-width:540px) {
  fieldset {display:flex; flex-direction:column; margin:10px 0 14px}
  .field {display:grid; grid-template-columns:4em minmax(0,1fr); align-items:center; gap:10px}
  .week {gap:3px}
  .pair select {padding-inline:5px}
}
@container(max-width:360px) {
  .field:has(.week),.field:has([aria-label="每月次序"]) {grid-template-columns:1fr; gap:6px}
}
</style>
